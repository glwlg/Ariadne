using System.Diagnostics;
using System.Globalization;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Shapes;
using System.Windows.Threading;
using Microsoft.Win32;
using WpfBrushes = System.Windows.Media.Brushes;
using WpfButton = System.Windows.Controls.Button;
using WpfRectangle = System.Windows.Shapes.Rectangle;

namespace Fancun.CaptureHost;

/// <summary>
/// Manages an active auto-scrolling long-screenshot session across any Windows app:
/// - Click-through hollow border strictly outside the capture rect + WDA_EXCLUDEFROMCAPTURE
/// - Floating pure-white control bar with live stitched height/screen count and 1-click Finish/Cancel
/// - 3-tier universal scrolling (SendInput wheel -> focus + wheel -> keyboard Down/PageDown)
/// - Frame-settle waiting for smooth-scroll/lazy-load apps + adaptive wheel sizing + bottom detection
/// - Instant clipboard copy + Go history/autosave callback + quick Pin / Save As actions
/// </summary>
internal sealed class ScrollCaptureSession
{
    private const int HotKeyIdFinish = 0x5301;
    private const int BorderThicknessPx = 2;

    private static ScrollCaptureSession? _active;

    private readonly PixelRect _region;
    private readonly CaptureRequest _request;
    private readonly ScrollBorderWindow _borderWindow;
    private readonly ScrollControlWindow _controlWindow;
    private readonly Dispatcher _dispatcher;

    private volatile bool _stopRequested;
    private volatile bool _cancelRequested;
    private volatile bool _closed;

    private Thread? _workerThread;
    private byte[]? _finalPng;
    private int _finalWidth;
    private int _finalHeight;
    private string _savedCaptureId = "";
    private DispatcherTimer? _autoCloseTimer;

    private enum ScrollMethod
    {
        Wheel,
        KeyDown,
        PageDown
    }

    private ScrollCaptureSession(PixelRect region, CaptureRequest request)
    {
        _region = region;
        _request = request;
        _dispatcher = Application.Current.Dispatcher;

        _borderWindow = new ScrollBorderWindow(region);
        _controlWindow = new ScrollControlWindow(
            region,
            onFinish: RequestFinish,
            onCancel: CancelAndClose,
            onPin: PinFinalImage,
            onSaveAs: SaveFinalImageAs,
            onClose: CloseSession);
    }

    public static bool TryStart(PixelRect rawSelection, CaptureRequest request, out string errorMessage)
    {
        if (_active != null && !_active._closed)
        {
            _active.RequestFinish();
            errorMessage = "已有正在进行的滚动截图";
            return false;
        }

        if (rawSelection.Width < 32 || rawSelection.Height < 32)
        {
            errorMessage = "滚动截图区域过小";
            return false;
        }

        var session = new ScrollCaptureSession(rawSelection, request);
        _active = session;
        session.Start();
        errorMessage = "";
        return true;
    }

    public static void StopAll()
    {
        _active?.CancelAndClose();
    }

    private void Start()
    {
        _borderWindow.Show();
        _controlWindow.SetScrollingState(_region.Height, 1, "准备滚动...");
        _controlWindow.Show();
        _controlWindow.RegisterFinishHotKey();

        _workerThread = new Thread(RunScrollLoop)
        {
            IsBackground = true,
            Name = "FancunScrollCapture"
        };
        _workerThread.Start();
    }

    private void RequestFinish()
    {
        if (_closed) return;
        _stopRequested = true;
    }

    private void CancelAndClose()
    {
        if (_closed) return;
        _cancelRequested = true;
        _stopRequested = true;
        CloseSession();
    }

    private void RunScrollLoop()
    {
        var originalCursor = NativeMethods.CursorPos();
        var anchorX = _region.X + Math.Clamp((int)(_region.Width * 0.80), Math.Min(16, _region.Width / 2), Math.Max(_region.Width / 2, _region.Width - 28));
        var anchorY = _region.Y + _region.Height / 2;

        // Wait briefly for OverlayWindow dismissal + DWM composition + trigger key release.
        Thread.Sleep(150);
        if (_cancelRequested || _closed)
        {
            return;
        }

        ScrollCaptureStitcher stitcher;
        try
        {
            stitcher = new ScrollCaptureStitcher(_region.Width, _region.Height);
        }
        catch (Exception ex)
        {
            FinishWithError(ex.Message);
            return;
        }

        var stopReason = "已滚到底部";
        var method = ScrollMethod.Wheel;
        var triedFocus = false;
        var wheelDelta = ScrollCaptureStitcher.InitialWheelDeltaForRegion(_region.Height);
        var stallCount = 0;

        try
        {
            using var grabber = new ScreenRegionFrameGrabber(_region);
            var bufA = new byte[grabber.ByteLength];
            var bufB = new byte[grabber.ByteLength];

            // Capture Frame 0 (clean, cursor hidden by BitBlt).
            if (!grabber.CaptureInto(bufA, RegionRecordCursorMode.Hidden))
            {
                FinishWithError("无法捕获屏幕画面");
                return;
            }
            var first = stitcher.TryAppendFrame(bufA);
            UpdateProgress(first.TotalHeight, first.FrameCount, "自动滚动中...");

            // Place cursor inside the scroll container once so wheel events route to any app.
            NativeMethods.MoveCursor(anchorX, anchorY);
            WaitInterruptible(40);

            for (var step = 0; step < ScrollCaptureStitcher.MaxScrollSteps; step++)
            {
                if (_cancelRequested || _closed) return;
                if (_stopRequested)
                {
                    stopReason = "已提前结束";
                    break;
                }

                // Pause cleanly without fighting user's mouse when hovering over the control bar.
                if (IsCursorOverControlBar())
                {
                    UpdateProgress(stitcher.TotalHeight, stitcher.FrameCount, "已暂停（移开鼠标继续）");
                    if (!WaitInterruptible(50))
                    {
                        stopReason = "已提前结束";
                        break;
                    }
                    continue;
                }

                EnsureCursorInScrollRegion(anchorX, anchorY);
                SendScrollImpulse(method, wheelDelta);

                // Wait for smooth scrolling / lazy rendering to settle.
                if (!WaitForFrameSettled(grabber, stitcher, bufA, bufB, out var settledFrame))
                {
                    if (_cancelRequested || _closed) return;
                    stopReason = "已提前结束";
                    break;
                }

                var append = stitcher.TryAppendFrame(settledFrame);
                if (append.Status == ScrollAppendStatus.Stitched)
                {
                    stallCount = 0;
                    if (method == ScrollMethod.Wheel)
                    {
                        wheelDelta = ScrollCaptureStitcher.RecommendNextWheelDelta(wheelDelta, append.DeltaY, _region.Height);
                    }
                    UpdateProgress(append.TotalHeight, append.FrameCount, "自动滚动中...");
                    continue;
                }

                if (append.Status == ScrollAppendStatus.MaxHeightReached)
                {
                    UpdateProgress(append.TotalHeight, append.FrameCount, "已达最大高度");
                    stopReason = "已达最大高度";
                    break;
                }

                if (append.Status == ScrollAppendStatus.Overshoot)
                {
                    stallCount = 0;
                    if (method == ScrollMethod.Wheel)
                    {
                        wheelDelta = Math.Min(ScrollCaptureStitcher.MinWheelDelta, wheelDelta / 2);
                    }
                    // Keep the moved screen so no content is silently dropped even on full-page jumps.
                    var fallback = stitcher.TryAppendFrame(settledFrame, allowDisjointAppend: true);
                    UpdateProgress(fallback.TotalHeight, fallback.FrameCount, "自动滚动中...");
                    if (fallback.Status == ScrollAppendStatus.MaxHeightReached)
                    {
                        stopReason = "已达最大高度";
                        break;
                    }
                    continue;
                }

                // ScrollAppendStatus.Static — handle focus recovery, keyboard fallback, lazy-load wait, or bottom detection.
                stallCount++;
                if (stitcher.FrameCount == 1 && !triedFocus)
                {
                    triedFocus = true;
                    TryFocusTargetWindow(anchorX, anchorY);
                    NativeMethods.MoveCursor(anchorX, anchorY);
                    if (!WaitInterruptible(120))
                    {
                        stopReason = "已提前结束";
                        break;
                    }
                    stallCount = 0;
                    continue;
                }

                if (stitcher.FrameCount == 1 && method == ScrollMethod.Wheel && stallCount == 1)
                {
                    // App ignored mouse wheel even when focused — switch to Down arrow fallback.
                    method = ScrollMethod.KeyDown;
                    UpdateProgress(stitcher.TotalHeight, stitcher.FrameCount, "切换键盘滚动...");
                    continue;
                }

                if (stitcher.FrameCount == 1 && method == ScrollMethod.KeyDown && stallCount == 2)
                {
                    // Last-resort PageDown fallback for custom viewers/PDFs/consoles.
                    method = ScrollMethod.PageDown;
                    continue;
                }

                if (stallCount == 1)
                {
                    // Give lazy-loading web pages/feeds one extra stronger nudge + grace period.
                    if (method == ScrollMethod.Wheel)
                    {
                        wheelDelta = Math.Max(ScrollCaptureStitcher.MaxWheelDelta, wheelDelta - 120);
                    }
                    if (!WaitInterruptible(220))
                    {
                        stopReason = "已提前结束";
                        break;
                    }
                    continue;
                }

                if (stallCount >= 3)
                {
                    stopReason = "已滚到底部";
                    break;
                }

                if (!WaitInterruptible(180))
                {
                    stopReason = "已提前结束";
                    break;
                }
            }
        }
        catch (Exception ex)
        {
            NativeMethods.MoveCursor(originalCursor.X, originalCursor.Y);
            FinishWithError("滚动截图失败: " + ex.Message);
            return;
        }
        finally
        {
            NativeMethods.MoveCursor(originalCursor.X, originalCursor.Y);
        }

        if (_cancelRequested || _closed)
        {
            return;
        }

        // Encode stitched full-resolution PNG (never downscale long scrolling height!).
        UpdateProgress(stitcher.TotalHeight, stitcher.FrameCount, "正在拼接生成...");
        byte[] pngBytes;
        int outW;
        int outH;
        try
        {
            var bgr24 = stitcher.BuildFinalBgr24(out outW, out outH, out var stride);
            pngBytes = EncodeLongPng(bgr24, outW, outH, stride, _request.Quality);
        }
        catch (Exception ex)
        {
            FinishWithError("拼接图片失败: " + ex.Message);
            return;
        }

        if (_cancelRequested || _closed)
        {
            return;
        }

        _finalPng = pngBytes;
        _finalWidth = outW;
        _finalHeight = outH;

        // Copy immediately to clipboard on UI thread (STA) and persist to Fancun history/autosave in background.
        var reasonText = stopReason;
        _dispatcher.BeginInvoke(() =>
        {
            if (_closed || _cancelRequested) return;
            var copied = false;
            try
            {
                NativeClipboard.WritePngWithRetry(pngBytes);
                copied = true;
            }
            catch
            {
                // Still allow manual Save As / Pin even if clipboard is temporarily locked.
            }

            _borderWindow.HideFromSession();
            _controlWindow.UnregisterFinishHotKey();
            var summary = $"{reasonText} · {outW}×{outH}" + (copied ? " · 已复制" : "");
            _controlWindow.SetDoneState(summary);
            StartAutoCloseTimer();

            _ = PersistToHistoryAsync(pngBytes);
        });
    }

    private bool WaitForFrameSettled(
        ScreenRegionFrameGrabber grabber,
        ScrollCaptureStitcher stitcher,
        byte[] bufA,
        byte[] bufB,
        out byte[] settled)
    {
        settled = bufA;
        if (!WaitInterruptible(115))
        {
            return false;
        }
        if (!grabber.CaptureInto(bufA, RegionRecordCursorMode.Hidden))
        {
            return false;
        }
        if (!WaitInterruptible(75))
        {
            settled = bufA;
            return false;
        }
        if (!grabber.CaptureInto(bufB, RegionRecordCursorMode.Hidden))
        {
            settled = bufA;
            return false;
        }

        var waitSw = Stopwatch.StartNew();
        while (!stitcher.AreFramesStatic(bufA, bufB) && waitSw.ElapsedMilliseconds < 440)
        {
            (bufA, bufB) = (bufB, bufA);
            if (!WaitInterruptible(65))
            {
                settled = bufA;
                return false;
            }
            if (!grabber.CaptureInto(bufB, RegionRecordCursorMode.Hidden))
            {
                settled = bufA;
                return false;
            }
        }

        settled = bufB;
        return true;
    }

    private bool WaitInterruptible(int durationMs)
    {
        var sw = Stopwatch.StartNew();
        while (sw.ElapsedMilliseconds < durationMs)
        {
            if (_cancelRequested || _closed)
            {
                return false;
            }
            if (_stopRequested || PollUserStopInput())
            {
                _stopRequested = true;
                return false;
            }
            var remain = durationMs - (int)sw.ElapsedMilliseconds;
            if (remain <= 0) break;
            Thread.Sleep(Math.Min(15, remain));
        }
        if (_stopRequested || PollUserStopInput())
        {
            _stopRequested = true;
            return false;
        }
        return !_cancelRequested && !_closed;
    }

    private static bool PollUserStopInput()
    {
        return NativeMethods.IsVirtualKeyDown(NativeMethods.VkEscape)
            || NativeMethods.IsVirtualKeyDown(NativeMethods.VkReturn)
            || NativeMethods.IsVirtualKeyDown(NativeMethods.VkSpace)
            || NativeMethods.IsVirtualKeyDown(NativeMethods.VkRightButton);
    }

    private bool IsCursorOverControlBar()
    {
        var pt = NativeMethods.CursorPos();
        var rect = _controlWindow.CurrentBoundsPx;
        return pt.X >= rect.X - 10
            && pt.X <= rect.Right + 10
            && pt.Y >= rect.Y - 10
            && pt.Y <= rect.Bottom + 10;
    }

    private void EnsureCursorInScrollRegion(int anchorX, int anchorY)
    {
        var pt = NativeMethods.CursorPos();
        var inside = pt.X >= _region.X + 4
            && pt.X <= _region.Right - 4
            && pt.Y >= _region.Y + 4
            && pt.Y <= _region.Bottom - 4;
        if (!inside)
        {
            NativeMethods.MoveCursor(anchorX, anchorY);
        }
    }

    private static void SendScrollImpulse(ScrollMethod method, int wheelDelta)
    {
        if (method == ScrollMethod.Wheel)
        {
            var abs = Math.Abs(wheelDelta);
            if (abs <= 120)
            {
                NativeMethods.SendMouseWheel(wheelDelta);
                return;
            }
            var sign = wheelDelta < 0 ? -1 : 1;
            var ticks = abs / 120;
            var rem = abs % 120;
            for (var i = 0; i < ticks; i++)
            {
                NativeMethods.SendMouseWheel(sign * 120);
                if (i + 1 < ticks || rem > 0)
                {
                    Thread.Sleep(12);
                }
            }
            if (rem > 0)
            {
                NativeMethods.SendMouseWheel(sign * rem);
            }
            return;
        }

        if (method == ScrollMethod.KeyDown)
        {
            for (var i = 0; i < 4; i++)
            {
                NativeMethods.SendKeyTap(NativeMethods.VkDown);
                Thread.Sleep(12);
            }
            return;
        }

        NativeMethods.SendKeyTap(NativeMethods.VkPageDown);
    }

    private static void TryFocusTargetWindow(int x, int y)
    {
        var hwnd = NativeMethods.RootWindowAtPoint(x, y);
        if (hwnd != IntPtr.Zero)
        {
            NativeMethods.RestoreAndFocusWindow(hwnd);
        }
    }

    private static byte[] EncodeLongPng(byte[] bgr24, int width, int height, int stride, int quality)
    {
        if (CaptureImagePolicy.ShouldCompressForSize(quality)
            && CaptureImagePolicy.TryQuantizeBgr24ToIndexed8(bgr24, width, height, stride, out var indices, out var paletteRgb, out _))
        {
            var palCount = paletteRgb.Length / 3;
            var colors = new Color[palCount];
            for (var i = 0; i < palCount; i++)
            {
                colors[i] = Color.FromRgb(paletteRgb[i * 3], paletteRgb[i * 3 + 1], paletteRgb[i * 3 + 2]);
            }
            var indexed = BitmapSource.Create(width, height, 96, 96, PixelFormats.Indexed8, new BitmapPalette(colors), indices, width);
            indexed.Freeze();
            return EncodeBitmapSourceToPng(indexed);
        }

        var full = BitmapSource.Create(width, height, 96, 96, PixelFormats.Bgr24, null, bgr24, stride);
        full.Freeze();
        return EncodeBitmapSourceToPng(full);
    }

    private static byte[] EncodeBitmapSourceToPng(BitmapSource source)
    {
        var encoder = new PngBitmapEncoder();
        encoder.Frames.Add(BitmapFrame.Create(source));
        using var stream = new MemoryStream();
        encoder.Save(stream);
        return stream.ToArray();
    }

    private async Task PersistToHistoryAsync(byte[] pngBytes)
    {
        if (string.IsNullOrWhiteSpace(_request.CallbackPipeName))
        {
            return;
        }
        var tempPath = System.IO.Path.Combine(System.IO.Path.GetTempPath(), "fancun-scroll-" + Guid.NewGuid().ToString("N") + ".png");
        try
        {
            await File.WriteAllBytesAsync(tempPath, pngBytes);
            var resp = await PinActionClient.SendAsync(_request.CallbackPipeName, new PinActionRequest
            {
                Action = "scroll_save",
                NativePinId = Guid.NewGuid().ToString("N"),
                ImagePath = tempPath
            });
            if (resp.Ok && !string.IsNullOrWhiteSpace(resp.CaptureId))
            {
                _savedCaptureId = resp.CaptureId.Trim();
            }
        }
        catch
        {
            // Clipboard copy already succeeded; ignore transient history callback errors.
        }
        finally
        {
            try
            {
                if (File.Exists(tempPath)) File.Delete(tempPath);
            }
            catch
            {
                // Ignore temp cleanup failure.
            }
        }
    }

    private void UpdateProgress(int totalHeight, int frames, string label)
    {
        _dispatcher.BeginInvoke(() =>
        {
            if (_closed) return;
            _controlWindow.SetScrollingState(totalHeight, frames, label);
        });
    }

    private void FinishWithError(string message)
    {
        _dispatcher.BeginInvoke(() =>
        {
            if (_closed) return;
            _borderWindow.HideFromSession();
            _controlWindow.UnregisterFinishHotKey();
            _controlWindow.SetErrorState(message);
            StartAutoCloseTimer(seconds: 4);
        });
    }

    private void PinFinalImage()
    {
        StopAutoCloseTimer();
        var png = _finalPng;
        var captureId = _savedCaptureId;
        var pipeName = _request.CallbackPipeName;
        var regionX = _region.X;
        var regionY = _region.Y;
        var width = _finalWidth;
        var height = _finalHeight;
        CloseSession();

        if (string.IsNullOrWhiteSpace(pipeName))
        {
            return;
        }
        if (string.IsNullOrWhiteSpace(captureId) && (png == null || png.Length == 0))
        {
            return;
        }
        _ = Task.Run(async () =>
        {
            var tempPath = "";
            try
            {
                if (string.IsNullOrWhiteSpace(captureId) && png != null)
                {
                    tempPath = System.IO.Path.Combine(System.IO.Path.GetTempPath(), "fancun-scroll-pin-" + Guid.NewGuid().ToString("N") + ".png");
                    await File.WriteAllBytesAsync(tempPath, png);
                }
                await PinActionClient.SendAsync(pipeName, new PinActionRequest
                {
                    Action = "pin_image",
                    CaptureId = captureId,
                    ImagePath = tempPath,
                    X = regionX,
                    Y = regionY,
                    Width = width,
                    Height = height,
                    Title = "滚动长截图"
                });
            }
            catch
            {
                // Ignore transient IPC errors after session close.
            }
            finally
            {
                if (!string.IsNullOrEmpty(tempPath))
                {
                    try { if (File.Exists(tempPath)) File.Delete(tempPath); } catch { }
                }
            }
        });
    }

    private void SaveFinalImageAs()
    {
        StopAutoCloseTimer();
        var png = _finalPng;
        if (png == null || png.Length == 0)
        {
            CloseSession();
            return;
        }
        var dialog = new SaveFileDialog
        {
            Title = "保存滚动截图",
            Filter = "PNG 图片|*.png|JPEG 图片|*.jpg;*.jpeg",
            FileName = "Fancun_Scroll_" + DateTime.Now.ToString("yyyyMMdd_HHmmss", CultureInfo.InvariantCulture) + ".png",
            AddExtension = true,
            DefaultExt = ".png"
        };
        if (!string.IsNullOrWhiteSpace(_request.SaveDir) && Directory.Exists(_request.SaveDir))
        {
            dialog.InitialDirectory = _request.SaveDir;
        }
        if (dialog.ShowDialog(_controlWindow) == true)
        {
            try
            {
                if (CaptureImagePolicy.IsJpegPath(dialog.FileName))
                {
                    using var ms = new MemoryStream(png);
                    var decoder = BitmapDecoder.Create(ms, BitmapCreateOptions.PreservePixelFormat, BitmapCacheOption.OnLoad);
                    var jpeg = new JpegBitmapEncoder { QualityLevel = CaptureImagePolicy.NormalizeQuality(_request.Quality) };
                    jpeg.Frames.Add(BitmapFrame.Create(decoder.Frames[0]));
                    using var fs = File.Create(dialog.FileName);
                    jpeg.Save(fs);
                }
                else
                {
                    File.WriteAllBytes(dialog.FileName, png);
                }
            }
            catch
            {
                // Ignore save error after closing dialog.
            }
            CloseSession();
        }
        else
        {
            StartAutoCloseTimer();
        }
    }

    private void StartAutoCloseTimer(int seconds = 10)
    {
        StopAutoCloseTimer();
        _autoCloseTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(seconds) };
        _autoCloseTimer.Tick += (_, _) =>
        {
            if (_controlWindow.IsMouseOver) return;
            CloseSession();
        };
        _autoCloseTimer.Start();
    }

    private void StopAutoCloseTimer()
    {
        if (_autoCloseTimer != null)
        {
            _autoCloseTimer.Stop();
            _autoCloseTimer = null;
        }
    }

    private void CloseSession()
    {
        if (_closed) return;
        _closed = true;
        _stopRequested = true;
        StopAutoCloseTimer();
        _controlWindow.UnregisterFinishHotKey();
        _borderWindow.CloseFromSession();
        _controlWindow.CloseFromSession();
        if (ReferenceEquals(_active, this))
        {
            _active = null;
        }
    }

    private sealed class ScrollBorderWindow : Window
    {
        private bool _allowClose;
        private readonly PixelRect _outerRect;

        public ScrollBorderWindow(PixelRect captureRegion)
        {
            _outerRect = new PixelRect(
                captureRegion.X - BorderThicknessPx,
                captureRegion.Y - BorderThicknessPx,
                captureRegion.Width + BorderThicknessPx * 2,
                captureRegion.Height + BorderThicknessPx * 2);

            WindowStyle = WindowStyle.None;
            ResizeMode = ResizeMode.NoResize;
            ShowInTaskbar = false;
            ShowActivated = false;
            Topmost = true;
            AllowsTransparency = true;
            Background = WpfBrushes.Transparent;
            IsHitTestVisible = false;

            Content = new Border
            {
                BorderBrush = NativeVisuals.Brush(180, 105, 14), // Warm Fancun gold accent
                BorderThickness = new Thickness(BorderThicknessPx),
                Background = null,
                SnapsToDevicePixels = true
            };

            SourceInitialized += (_, _) =>
            {
                NativeMethods.SetWindowExcludeFromCapture(this);
                NativeMethods.SetWindowClickThroughOverlay(this);
                NativeMethods.PlaceWindowInPhysicalPixelsNoActivate(this, _outerRect.X, _outerRect.Y, _outerRect.Width, _outerRect.Height);
            };
            Closing += (_, args) =>
            {
                if (!_allowClose)
                {
                    args.Cancel = true;
                    Hide();
                }
            };
        }

        public void HideFromSession() => Hide();

        public void CloseFromSession()
        {
            _allowClose = true;
            Close();
        }
    }

    private sealed class ScrollControlWindow : Window
    {
        private readonly PixelRect _region;
        private readonly Action _onFinish;
        private readonly Action _onCancel;
        private readonly Action _onPin;
        private readonly Action _onSaveAs;
        private readonly Action _onClose;

        private readonly Ellipse _dot;
        private readonly TextBlock _statusText;
        private readonly StackPanel _buttonRow;

        private bool _allowClose;
        private bool _hotKeyRegistered;
        private HwndSource? _hwndSource;
        private PixelRect _currentBoundsPx;

        public PixelRect CurrentBoundsPx => _currentBoundsPx;

        public ScrollControlWindow(
            PixelRect region,
            Action onFinish,
            Action onCancel,
            Action onPin,
            Action onSaveAs,
            Action onClose)
        {
            _region = region;
            _onFinish = onFinish;
            _onCancel = onCancel;
            _onPin = onPin;
            _onSaveAs = onSaveAs;
            _onClose = onClose;

            WindowStyle = WindowStyle.None;
            ResizeMode = ResizeMode.NoResize;
            SizeToContent = SizeToContent.WidthAndHeight;
            ShowInTaskbar = false;
            ShowActivated = false;
            Topmost = true;
            AllowsTransparency = true;
            Background = WpfBrushes.Transparent;

            _dot = new Ellipse
            {
                Width = 8,
                Height = 8,
                Fill = NativeVisuals.Brush(180, 105, 14),
                Margin = new Thickness(0, 0, 8, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            _statusText = new TextBlock
            {
                FontFamily = NativeVisuals.ToolbarFont,
                FontSize = 12,
                FontWeight = FontWeights.SemiBold,
                Foreground = NativeVisuals.Brush(0, 0, 0),
                VerticalAlignment = VerticalAlignment.Center,
                Margin = new Thickness(0, 0, 10, 0)
            };
            _buttonRow = new StackPanel
            {
                Orientation = Orientation.Horizontal,
                VerticalAlignment = VerticalAlignment.Center
            };

            var row = new StackPanel
            {
                Orientation = Orientation.Horizontal,
                VerticalAlignment = VerticalAlignment.Center
            };
            row.Children.Add(_dot);
            row.Children.Add(_statusText);
            row.Children.Add(_buttonRow);

            var card = new Border
            {
                Background = NativeVisuals.Brush(255, 255, 255),
                BorderBrush = NativeVisuals.Brush(229, 229, 229),
                BorderThickness = new Thickness(1),
                CornerRadius = new CornerRadius(8),
                Padding = new Thickness(12, 6, 8, 6),
                Margin = new Thickness(8),
                Effect = NativeVisuals.Shadow(50, 20, 6),
                Child = row
            };
            Content = card;

            SourceInitialized += (_, _) =>
            {
                NativeMethods.SetWindowExcludeFromCapture(this);
                NativeMethods.SetWindowNoActivate(this);
                _hwndSource = HwndSource.FromHwnd(new WindowInteropHelper(this).Handle);
                _hwndSource?.AddHook(WndProc);
                PositionBar();
            };
            SizeChanged += (_, _) => PositionBar();
            Closing += (_, args) =>
            {
                if (!_allowClose)
                {
                    args.Cancel = true;
                    Hide();
                }
            };
        }

        public void RegisterFinishHotKey()
        {
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd != IntPtr.Zero && !_hotKeyRegistered)
            {
                _hotKeyRegistered = NativeMethods.TryRegisterGlobalHotKey(hwnd, HotKeyIdFinish, 0, NativeMethods.VkF10);
            }
        }

        public void UnregisterFinishHotKey()
        {
            if (!_hotKeyRegistered) return;
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd != IntPtr.Zero)
            {
                NativeMethods.TryUnregisterGlobalHotKey(hwnd, HotKeyIdFinish);
            }
            _hotKeyRegistered = false;
        }

        public void SetScrollingState(int totalHeight, int frames, string label)
        {
            _dot.Fill = NativeVisuals.Brush(180, 105, 14);
            _statusText.Text = $"{label}  {totalHeight}px · {frames}屏";
            if (_buttonRow.Tag as string != "scrolling")
            {
                _buttonRow.Tag = "scrolling";
                _buttonRow.Children.Clear();
                _buttonRow.Children.Add(PillButton("完成 (Esc)", primary: true, _onFinish));
                _buttonRow.Children.Add(PillButton("取消", primary: false, _onCancel));
            }
        }

        public void SetDoneState(string summary)
        {
            _dot.Fill = NativeVisuals.Brush(37, 99, 235);
            _statusText.Text = summary;
            _buttonRow.Tag = "done";
            _buttonRow.Children.Clear();
            _buttonRow.Children.Add(PillButton("贴图", primary: false, _onPin));
            _buttonRow.Children.Add(PillButton("另存为", primary: true, _onSaveAs));
            _buttonRow.Children.Add(PillButton("关闭", primary: false, _onClose));
        }

        public void SetErrorState(string error)
        {
            _dot.Fill = NativeVisuals.Brush(220, 38, 38);
            _statusText.Text = error;
            _buttonRow.Tag = "error";
            _buttonRow.Children.Clear();
            _buttonRow.Children.Add(PillButton("关闭", primary: false, _onClose));
        }

        public void CloseFromSession()
        {
            UnregisterFinishHotKey();
            _hwndSource?.RemoveHook(WndProc);
            _allowClose = true;
            Close();
        }

        private IntPtr WndProc(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
        {
            if (msg == NativeMethods.WmHotkey && wParam.ToInt32() == HotKeyIdFinish)
            {
                _onFinish();
                handled = true;
            }
            return IntPtr.Zero;
        }

        private void PositionBar()
        {
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd == IntPtr.Zero) return;

            var (scaleX, scaleY) = NativeMethods.DpiScaleForPoint(_region.X + _region.Width / 2, _region.Y + _region.Height / 2);
            var wPx = Math.Max(220, (int)Math.Round(ActualWidth * scaleX));
            var hPx = Math.Max(48, (int)Math.Round(ActualHeight * scaleY));

            var targetMonitor = FindMonitorForRegion(_region);
            var x = Math.Clamp(_region.X + (_region.Width - wPx) / 2, targetMonitor.X + 4, Math.Max(targetMonitor.X + 4, targetMonitor.Right - wPx - 4));
            var belowY = _region.Bottom + 8;
            var aboveY = _region.Y - hPx - 8;
            int y;
            if (belowY + hPx <= targetMonitor.Bottom - 4)
            {
                y = belowY;
            }
            else if (aboveY >= targetMonitor.Y + 4)
            {
                y = aboveY;
            }
            else
            {
                y = Math.Clamp(targetMonitor.Bottom - hPx - 12, targetMonitor.Y + 4, targetMonitor.Bottom - hPx);
            }

            NativeMethods.PlaceWindowInPhysicalPixelsNoActivate(this, x, y, wPx, hPx);
            _currentBoundsPx = new PixelRect(x, y, wPx, hPx);
        }

        private static PixelRect FindMonitorForRegion(PixelRect region)
        {
            var cx = region.X + region.Width / 2;
            var cy = region.Y + region.Height / 2;
            var bounds = NativeMethods.MonitorBounds();
            foreach (var m in bounds)
            {
                if (cx >= m.X && cx < m.X + m.Width && cy >= m.Y && cy < m.Y + m.Height)
                {
                    return new PixelRect(m.X, m.Y, m.Width, m.Height);
                }
            }
            if (bounds.Count > 0)
            {
                var first = bounds[0];
                return new PixelRect(first.X, first.Y, first.Width, first.Height);
            }
            return new PixelRect(0, 0, 1920, 1080);
        }

        private static WpfButton PillButton(string text, bool primary, Action onClick)
        {
            var btn = new WpfButton
            {
                Content = text,
                FontFamily = NativeVisuals.ToolbarFont,
                FontSize = 12,
                FontWeight = primary ? FontWeights.SemiBold : FontWeights.Normal,
                Padding = new Thickness(10, 4, 10, 4),
                Margin = new Thickness(4, 0, 0, 0),
                BorderThickness = new Thickness(1),
                BorderBrush = primary ? NativeVisuals.Brush(180, 105, 14) : NativeVisuals.Brush(229, 229, 229),
                Background = primary ? NativeVisuals.Brush(180, 105, 14) : NativeVisuals.Brush(255, 255, 255),
                Foreground = primary ? NativeVisuals.Brush(255, 255, 255) : NativeVisuals.Brush(0, 0, 0),
                Cursor = Cursors.Hand,
                Focusable = false
            };
            btn.Click += (_, _) => onClick();
            return btn;
        }
    }
}
