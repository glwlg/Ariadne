using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Shapes;
using System.Windows.Threading;
using WpfBrushes = System.Windows.Media.Brushes;
using WpfButton = System.Windows.Controls.Button;

namespace Fancun.CaptureHost;

/// <summary>
/// Borderless always-on-top live Picture-in-Picture window backed by a pure Win32 WS_EX_LAYERED
/// HWND (without WPF's CS_OWNDC restriction) + zero-copy DWM Thumbnail rendering.
/// Supports true see-through LWA_ALPHA opacity, OS-level WS_EX_TRANSPARENT click-through,
/// 8-way aspect-locked resize, wheel zoom, Ctrl+wheel opacity, and 2px edge-anchor KeepAlive.
/// </summary>
internal sealed class LivePinWindow
{
    private const string HostClassName = "FancunLivePinHostClass";
    private const uint WmDestroy = 0x0002;
    private const uint WmMove = 0x0003;
    private const uint WmSize = 0x0005;
    private const uint WmNcHitTest = 0x0084;
    private const uint WmKeyDown = 0x0100;
    private const uint WmLButtonDown = 0x0201;
    private const uint WmLButtonDblClk = 0x0203;
    private const uint WmRButtonUp = 0x0205;
    private const uint WmMouseWheel = 0x020A;
    private const uint WmSizing = 0x0214;
    private const int HtTransparent = -1;
    private const int HtClient = 1;
    private const int HtLeft = 10;
    private const int HtRight = 11;
    private const int HtTop = 12;
    private const int HtTopLeft = 13;
    private const int HtTopRight = 14;
    private const int HtBottom = 15;
    private const int HtBottomLeft = 16;
    private const int HtBottomRight = 17;
    private const int WmszLeft = 1;
    private const int WmszRight = 2;
    private const int WmszTop = 3;
    private const int WmszTopLeft = 4;
    private const int WmszTopRight = 5;
    private const int WmszBottom = 6;
    private const int WmszBottomLeft = 7;
    private const int WmszBottomRight = 8;
    private const int MkControl = 0x0008;
    private const int VkEscape = 0x1B;
    private const int VkZero = 0x30;
    private const int ResizeGripPx = 6;
    private const int BorderPx = 1;

    private static readonly Dictionary<IntPtr, LivePinWindow> ActiveWindows = new();
    private static readonly NativeMethods.NativeWndProc StaticWndProc = DispatchWndProc;
    private static bool _classRegistered;

    private readonly IntPtr _sourceHwnd;
    private readonly string _sourceTitle;
    private readonly PixelRect _initialCropInWindowRect;
    private readonly int _initialWindowRectWidth;
    private readonly int _initialWindowRectHeight;
    private readonly int _baseWidth;
    private readonly int _baseHeight;
    private readonly double _aspectRatio;
    private readonly int _initialScreenX;
    private readonly int _initialScreenY;
    private readonly string _callbackPipeName;
    private readonly DispatcherTimer _watchdogTimer;
    private readonly DispatcherTimer _hoverTimer;
    private readonly LivePinHudWindow _hud;

    private IntPtr _hwnd = IntPtr.Zero;
    private IntPtr _thumbnailHandle = IntPtr.Zero;
    private int _lastThumbSourceWidth;
    private int _lastThumbSourceHeight;
    private Int32Rect _lastSyncedHudRect;
    private bool _lastSyncedClickThrough;
    private double _opacity = 1.0;
    private bool _keepAliveActive;
    private bool _clickThrough;
    private bool _hudVisible;
    private bool _closed;
    private long _lastHoverMs;

    public LivePinWindow(LivePinTargetMatch target, int screenX, int screenY, string callbackPipeName)
    {
        _sourceHwnd = new IntPtr(target.Window.Handle);
        _sourceTitle = string.IsNullOrWhiteSpace(target.Window.Title) ? "实时浮窗" : target.Window.Title.Trim();
        _initialCropInWindowRect = target.SourceCrop;
        _initialWindowRectWidth = Math.Max(1, target.Window.WindowBounds.Width);
        _initialWindowRectHeight = Math.Max(1, target.Window.WindowBounds.Height);
        _baseWidth = Math.Max(LivePinGeometry.MinDimensionPx, target.SourceCrop.Width);
        _baseHeight = Math.Max(LivePinGeometry.MinDimensionPx, target.SourceCrop.Height);
        _aspectRatio = _baseWidth / (double)_baseHeight;
        _initialScreenX = screenX;
        _initialScreenY = screenY;
        _callbackPipeName = callbackPipeName.Trim();

        _hud = new LivePinHudWindow(
            _sourceTitle,
            onToggleKeepAlive: ToggleKeepAlive,
            onCycleOpacity: CycleOpacity,
            onToggleClickThrough: ToggleClickThrough,
            onJumpToSource: JumpToSourceWindow,
            onClose: Close,
            onBeginDrag: BeginNativeDrag);

        _watchdogTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(400) };
        _watchdogTimer.Tick += HandleWatchdogTick;

        _hoverTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(80) };
        _hoverTimer.Tick += HandleHoverPollTick;
    }

    public static void CloseAll()
    {
        foreach (var instance in ActiveWindows.Values.ToList())
        {
            instance.Close();
        }
    }

    public void Show()
    {
        EnsureWindowClassRegistered();

        uint exStyle = (uint)(NativeMethods.WsExLayered | NativeMethods.WsExToolWindow | 0x00000008L); // WS_EX_TOPMOST
        uint style = NativeMethods.WsPopup | NativeMethods.WsVisible;
        _hwnd = NativeMethods.CreateWindowExW(
            exStyle,
            HostClassName,
            "实时浮窗 - " + _sourceTitle,
            style,
            _initialScreenX,
            _initialScreenY,
            _baseWidth,
            _baseHeight,
            IntPtr.Zero,
            IntPtr.Zero,
            NativeMethods.GetModuleHandleW(null),
            IntPtr.Zero);

        if (_hwnd == IntPtr.Zero)
        {
            throw NativeMethods.LastWin32Error("CreateWindowExW");
        }

        ActiveWindows[_hwnd] = this;
        NativeMethods.SetHwndLayeredAlpha(_hwnd, _opacity, _clickThrough);
        UpdateBorderAccent();

        if (!NativeMethods.TryRegisterDwmThumbnail(_hwnd, _sourceHwnd, out _thumbnailHandle))
        {
            Close();
            throw new InvalidOperationException("DwmRegisterThumbnail failed for target window");
        }

        UpdateThumbnail();

        new WindowInteropHelper(_hud).Owner = _hwnd;
        _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
        SyncHudPosition(force: true);
        _hudVisible = true;
        _lastHoverMs = Environment.TickCount64 + 1600;
        _hud.Show();

        _watchdogTimer.Start();
        _hoverTimer.Start();
    }

    public void Close()
    {
        if (_closed)
        {
            return;
        }
        _closed = true;

        _watchdogTimer.Stop();
        _hoverTimer.Stop();

        NativeMethods.UnregisterDwmThumbnail(_thumbnailHandle);
        _thumbnailHandle = IntPtr.Zero;

        if (_keepAliveActive)
        {
            _keepAliveActive = false;
            LivePinKeepAliveManager.Release(_sourceHwnd, bringToFront: false);
        }

        try
        {
            _hud.CloseFromOwner();
        }
        catch
        {
            // HUD may already be closed.
        }

        var hwnd = _hwnd;
        _hwnd = IntPtr.Zero;
        if (hwnd != IntPtr.Zero)
        {
            ActiveWindows.Remove(hwnd);
            if (NativeMethods.IsWindowAlive(hwnd))
            {
                _ = NativeMethods.DestroyWindow(hwnd);
            }
        }
    }

    private static void EnsureWindowClassRegistered()
    {
        if (_classRegistered)
        {
            return;
        }
        var wc = new NativeMethods.WNDCLASSEX
        {
            cbSize = (uint)Marshal.SizeOf<NativeMethods.WNDCLASSEX>(),
            style = NativeMethods.CsDblClks, // Deliberately NO CS_OWNDC so WS_EX_LAYERED works!
            lpfnWndProc = StaticWndProc,
            hInstance = NativeMethods.GetModuleHandleW(null),
            hCursor = NativeMethods.LoadArrowCursor(),
            hbrBackground = NativeMethods.CreateSolidBrushRgb(18, 22, 31),
            lpszClassName = HostClassName
        };
        NativeMethods.RegisterClassExW(ref wc);
        _classRegistered = true;
    }

    private static IntPtr DispatchWndProc(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam)
    {
        if (ActiveWindows.TryGetValue(hwnd, out var instance))
        {
            return instance.HandleMessage(hwnd, msg, wParam, lParam);
        }
        return NativeMethods.DefWindowProcW(hwnd, msg, wParam, lParam);
    }

    private IntPtr HandleMessage(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam)
    {
        switch (msg)
        {
            case WmNcHitTest:
                if (_clickThrough)
                {
                    return new IntPtr(HtTransparent);
                }
                return new IntPtr(HitTestResizeBorder(lParam));

            case WmSizing:
                HandleSizingMessage(wParam.ToInt32(), lParam);
                return new IntPtr(1);

            case WmSize:
            case WmMove:
                UpdateThumbnail();
                SyncHudPosition(force: false);
                return IntPtr.Zero;

            case WmLButtonDown:
                BeginNativeDrag();
                return IntPtr.Zero;

            case WmLButtonDblClk:
                JumpToSourceWindow();
                return IntPtr.Zero;

            case WmRButtonUp:
                _hud.ShowContextMenu(BuildContextMenu());
                return IntPtr.Zero;

            case WmMouseWheel:
            {
                var delta = (short)((wParam.ToInt64() >> 16) & 0xFFFF);
                var ctrl = (wParam.ToInt64() & MkControl) != 0;
                if (ctrl)
                {
                    SetOpacity(_opacity + (delta > 0 ? 0.08 : -0.08));
                }
                else
                {
                    ZoomBy(delta > 0 ? 0.08 : -0.08);
                }
                return IntPtr.Zero;
            }

            case WmKeyDown:
            {
                var vk = wParam.ToInt32();
                if (vk == VkEscape)
                {
                    Close();
                    return IntPtr.Zero;
                }
                if (vk == VkZero && (Keyboard.Modifiers & ModifierKeys.Control) == ModifierKeys.Control)
                {
                    ResetZoom();
                    return IntPtr.Zero;
                }
                break;
            }

            case WmDestroy:
                if (!_closed)
                {
                    Close();
                }
                return IntPtr.Zero;
        }
        return NativeMethods.DefWindowProcW(hwnd, msg, wParam, lParam);
    }

    private Int32Rect CurrentRect()
    {
        NativeMethods.GetHwndRectAsInt32Rect(_hwnd, out var rect);
        return rect;
    }

    private int HitTestResizeBorder(IntPtr lParam)
    {
        var screenX = (short)(lParam.ToInt64() & 0xFFFF);
        var screenY = (short)((lParam.ToInt64() >> 16) & 0xFFFF);
        var rect = CurrentRect();
        var left = screenX < rect.X + ResizeGripPx;
        var right = screenX >= rect.X + rect.Width - ResizeGripPx;
        var top = screenY < rect.Y + ResizeGripPx;
        var bottom = screenY >= rect.Y + rect.Height - ResizeGripPx;

        if (top && left) return HtTopLeft;
        if (top && right) return HtTopRight;
        if (bottom && left) return HtBottomLeft;
        if (bottom && right) return HtBottomRight;
        if (left) return HtLeft;
        if (right) return HtRight;
        if (top) return HtTop;
        if (bottom) return HtBottom;
        return HtClient;
    }

    private void HandleSizingMessage(int edge, IntPtr lParam)
    {
        var rect = Marshal.PtrToStructure<Win32Rect>(lParam);
        var width = Math.Max(LivePinGeometry.MinDimensionPx, rect.Right - rect.Left);
        var height = Math.Max(LivePinGeometry.MinDimensionPx, rect.Bottom - rect.Top);

        var freeResize = (Keyboard.Modifiers & ModifierKeys.Shift) == ModifierKeys.Shift;
        if (!freeResize && _aspectRatio > 0)
        {
            if (edge is WmszLeft or WmszRight)
            {
                height = Math.Max(LivePinGeometry.MinDimensionPx, (int)Math.Round(width / _aspectRatio));
                rect.Bottom = rect.Top + height;
            }
            else if (edge is WmszTop or WmszBottom)
            {
                width = Math.Max(LivePinGeometry.MinDimensionPx, (int)Math.Round(height * _aspectRatio));
                rect.Right = rect.Left + width;
            }
            else
            {
                var targetHeight = Math.Max(LivePinGeometry.MinDimensionPx, (int)Math.Round(width / _aspectRatio));
                if (edge is WmszTopLeft or WmszTopRight)
                {
                    rect.Top = rect.Bottom - targetHeight;
                }
                else
                {
                    rect.Bottom = rect.Top + targetHeight;
                }
            }
        }
        else
        {
            if (edge is WmszLeft or WmszTopLeft or WmszBottomLeft)
            {
                rect.Left = rect.Right - width;
            }
            else
            {
                rect.Right = rect.Left + width;
            }
            if (edge is WmszTop or WmszTopLeft or WmszTopRight)
            {
                rect.Top = rect.Bottom - height;
            }
            else
            {
                rect.Bottom = rect.Top + height;
            }
        }

        Marshal.StructureToPtr(rect, lParam, false);
    }

    private void UpdateThumbnail()
    {
        if (_thumbnailHandle == IntPtr.Zero || _hwnd == IntPtr.Zero)
        {
            return;
        }
        var winRect = CurrentRect();
        var destW = Math.Max(1, winRect.Width - BorderPx * 2);
        var destH = Math.Max(1, winRect.Height - BorderPx * 2);
        var destination = new PixelRect(BorderPx, BorderPx, destW, destH);

        int srcW;
        int srcH;
        if (NativeMethods.TryQueryDwmThumbnailSourceSize(_thumbnailHandle, out var queriedW, out var queriedH))
        {
            srcW = queriedW;
            srcH = queriedH;
            _lastThumbSourceWidth = srcW;
            _lastThumbSourceHeight = srcH;
        }
        else if (_lastThumbSourceWidth > 0 && _lastThumbSourceHeight > 0)
        {
            srcW = _lastThumbSourceWidth;
            srcH = _lastThumbSourceHeight;
        }
        else
        {
            srcW = _initialWindowRectWidth;
            srcH = _initialWindowRectHeight;
        }

        var sourceCrop = WindowTargetResolver.ScaleCropToThumbnailSource(
            _initialCropInWindowRect,
            _initialWindowRectWidth,
            _initialWindowRectHeight,
            srcW,
            srcH);

        NativeMethods.UpdateDwmThumbnail(_thumbnailHandle, sourceCrop, destination, 255);
    }

    private void HandleWatchdogTick(object? sender, EventArgs e)
    {
        if (_closed)
        {
            return;
        }
        if (!NativeMethods.IsWindowAlive(_sourceHwnd))
        {
            Close();
            return;
        }

        if (_keepAliveActive)
        {
            LivePinKeepAliveManager.EnsureStillAnchored(_sourceHwnd);
        }

        if (_thumbnailHandle != IntPtr.Zero &&
            NativeMethods.TryQueryDwmThumbnailSourceSize(_thumbnailHandle, out var w, out var h) &&
            (w != _lastThumbSourceWidth || h != _lastThumbSourceHeight))
        {
            UpdateThumbnail();
        }
    }

    private void HandleHoverPollTick(object? sender, EventArgs e)
    {
        if (_closed || _hwnd == IntPtr.Zero)
        {
            return;
        }
        if (_clickThrough)
        {
            if (!_hud.IsVisible)
            {
                SyncHudPosition(force: true);
                _hud.Show();
            }
            else
            {
                SyncHudPosition(force: false);
            }
            return;
        }

        var cursor = NativeMethods.CursorPos();
        var rect = CurrentRect();
        var insidePin = cursor.X >= rect.X && cursor.X < rect.X + rect.Width &&
                        cursor.Y >= rect.Y && cursor.Y < rect.Y + rect.Height;
        var insideHud = false;
        if (_hudVisible && _hud.IsVisible)
        {
            var hudRect = NativeMethods.WindowRect(_hud);
            insideHud = cursor.X >= hudRect.X && cursor.X < hudRect.X + hudRect.Width &&
                        cursor.Y >= hudRect.Y && cursor.Y < hudRect.Y + hudRect.Height;
        }
        var menuOpen = _hud.IsContextMenuOpen;

        var now = Environment.TickCount64;
        if ((insidePin || insideHud) && !menuOpen)
        {
            _lastHoverMs = Math.Max(_lastHoverMs, now);
            if (!_hudVisible)
            {
                _hudVisible = true;
                SyncHudPosition(force: true);
                _hud.Show();
            }
        }
        else if (_hudVisible && !menuOpen && now - _lastHoverMs >= 320)
        {
            _hudVisible = false;
            _hud.Hide();
        }
    }

    private void SyncHudPosition(bool force)
    {
        if (_hwnd == IntPtr.Zero || _closed)
        {
            return;
        }
        var rect = CurrentRect();
        if (!force && rect == _lastSyncedHudRect && _clickThrough == _lastSyncedClickThrough)
        {
            return;
        }
        _lastSyncedHudRect = rect;
        _lastSyncedClickThrough = _clickThrough;
        _hud.PositionForOwner(rect, _clickThrough);
    }

    private void BeginNativeDrag()
    {
        if (_clickThrough || _hwnd == IntPtr.Zero)
        {
            return;
        }
        NativeMethods.ReleaseCapture();
        NativeMethods.SendMessageW(_hwnd, NativeMethods.WmNcLButtonDown, new IntPtr(NativeMethods.HtCaption), IntPtr.Zero);
    }

    private void ZoomBy(double delta)
    {
        var rect = CurrentRect();
        var currentZoom = rect.Width / (double)_baseWidth;
        var nextZoom = Math.Clamp(currentZoom + delta, LivePinGeometry.MinZoom, LivePinGeometry.MaxZoom);
        var (nextW, nextH) = LivePinGeometry.ComputeZoomedSize(_baseWidth, _baseHeight, nextZoom);
        NativeMethods.PlaceHwndInPhysicalPixels(_hwnd, rect.X, rect.Y, nextW, nextH);
        UpdateThumbnail();
        SyncHudPosition(force: true);
    }

    private void ResetZoom()
    {
        var rect = CurrentRect();
        NativeMethods.PlaceHwndInPhysicalPixels(_hwnd, rect.X, rect.Y, _baseWidth, _baseHeight);
        UpdateThumbnail();
        SyncHudPosition(force: true);
        _hud.ShowToast("100% 原始尺寸");
    }

    private void ToggleKeepAlive()
    {
        if (!_keepAliveActive)
        {
            if (LivePinKeepAliveManager.Acquire(_sourceHwnd))
            {
                _keepAliveActive = true;
                UpdateBorderAccent();
                _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
                _hud.ShowToast("后台保活已开启 (2px 边缘收纳)");
            }
            else
            {
                _hud.ShowToast("目标窗口权限受限，无法后台收纳");
            }
        }
        else
        {
            _keepAliveActive = false;
            LivePinKeepAliveManager.Release(_sourceHwnd, bringToFront: false);
            UpdateBorderAccent();
            _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
            _hud.ShowToast("原窗口已归位");
        }
    }

    private void CycleOpacity()
    {
        SetOpacity(LivePinGeometry.NextOpacity(_opacity));
    }

    private void SetOpacity(double nextOpacity)
    {
        _opacity = LivePinGeometry.ClampOpacity(nextOpacity);
        NativeMethods.SetHwndLayeredAlpha(_hwnd, _opacity, _clickThrough);
        _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
        _hud.ShowToast($"透明度 {(int)Math.Round(_opacity * 100)}%");
    }

    private void ToggleClickThrough()
    {
        _clickThrough = !_clickThrough;
        NativeMethods.SetHwndLayeredAlpha(_hwnd, _opacity, _clickThrough);
        UpdateBorderAccent();
        _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
        SyncHudPosition(force: true);
        if (_clickThrough)
        {
            _hudVisible = true;
            _hud.Show();
        }
        else
        {
            _lastHoverMs = Environment.TickCount64 + 600;
            _hud.ShowToast("已关闭鼠标穿透");
        }
    }

    private void JumpToSourceWindow()
    {
        if (_keepAliveActive)
        {
            _keepAliveActive = false;
            LivePinKeepAliveManager.ForceRestore(_sourceHwnd, bringToFront: true);
            UpdateBorderAccent();
            _hud.UpdateState(_keepAliveActive, _opacity, _clickThrough);
            _hud.ShowToast("已恢复并切回原窗口");
            return;
        }
        NativeMethods.RestoreAndFocusWindow(_sourceHwnd);
    }

    private void SnapshotToStaticPin()
    {
        try
        {
            var png = CaptureCurrentFramePng(out var rect);
            if (png.Length == 0)
            {
                _hud.ShowToast("抓拍失败");
                return;
            }
            var pipeName = _callbackPipeName;
            if (string.IsNullOrWhiteSpace(pipeName))
            {
                _hud.ShowToast("贴图服务不可用");
                return;
            }
            _ = Task.Run(async () =>
            {
                var tempPath = System.IO.Path.Combine(System.IO.Path.GetTempPath(), "fancun-livepin-snap-" + Guid.NewGuid().ToString("N") + ".png");
                try
                {
                    await File.WriteAllBytesAsync(tempPath, png);
                    var resp = await PinActionClient.SendAsync(pipeName, new PinActionRequest
                    {
                        Action = "pin_image",
                        ImagePath = tempPath,
                        X = rect.X + 20,
                        Y = rect.Y + 20,
                        Width = rect.Width,
                        Height = rect.Height,
                        Title = "浮窗抓拍"
                    });
                    _ = _hud.Dispatcher.BeginInvoke(() =>
                    {
                        if (!_closed)
                        {
                            _hud.ShowToast(resp.Ok ? "已转为静态贴图" : (string.IsNullOrWhiteSpace(resp.Message) ? "贴图失败" : resp.Message));
                        }
                    });
                }
                catch
                {
                    _ = _hud.Dispatcher.BeginInvoke(() =>
                    {
                        if (!_closed)
                        {
                            _hud.ShowToast("贴图失败");
                        }
                    });
                }
                finally
                {
                    try { if (File.Exists(tempPath)) File.Delete(tempPath); } catch { }
                }
            });
        }
        catch
        {
            _hud.ShowToast("抓拍失败");
        }
    }

    private void CopyCurrentFrame()
    {
        try
        {
            var png = CaptureCurrentFramePng(out _);
            if (png.Length == 0)
            {
                _hud.ShowToast("复制失败");
                return;
            }
            NativeClipboard.WritePngWithRetry(png);
            _hud.ShowToast("当前帧已复制");
        }
        catch
        {
            _hud.ShowToast("复制失败");
        }
    }

    private byte[] CaptureCurrentFramePng(out Int32Rect captureRect)
    {
        var hudWasVisible = _hud.IsVisible;
        if (hudWasVisible)
        {
            _hud.Hide();
        }
        try
        {
            var rect = CurrentRect();
            captureRect = new Int32Rect(
                rect.X + BorderPx,
                rect.Y + BorderPx,
                Math.Max(1, rect.Width - BorderPx * 2),
                Math.Max(1, rect.Height - BorderPx * 2));
            var frame = NativeMethods.CaptureRegion(captureRect);
            var encoder = new PngBitmapEncoder();
            encoder.Frames.Add(BitmapFrame.Create(frame));
            using var stream = new MemoryStream();
            encoder.Save(stream);
            return stream.ToArray();
        }
        finally
        {
            if (hudWasVisible)
            {
                _hud.Show();
            }
        }
    }

    private void UpdateBorderAccent()
    {
        // COLORREF is 0x00BBGGRR: KeepAlive uses amber (#F59E0B -> 0x000B9EF5), active uses sky blue (#38BDF8 -> 0x00F8BD38).
        uint borderBgr = _keepAliveActive ? 0x000B9EF5u : _clickThrough ? 0x0094A3B8u : 0x00F8BD38u;
        NativeMethods.ApplyWin11RoundedCorners(_hwnd, borderBgr);
    }

    private ContextMenu BuildContextMenu()
    {
        var menu = new ContextMenu();
        menu.Items.Add(MenuItem("跳回原窗口", (_, _) => JumpToSourceWindow()));
        var keepAliveItem = MenuItem("后台保活收纳 (2px 边缘保活)", (_, _) => ToggleKeepAlive());
        keepAliveItem.IsCheckable = true;
        keepAliveItem.IsChecked = _keepAliveActive;
        menu.Items.Add(keepAliveItem);

        var clickThroughItem = MenuItem("鼠标穿透模式", (_, _) => ToggleClickThrough());
        clickThroughItem.IsCheckable = true;
        clickThroughItem.IsChecked = _clickThrough;
        menu.Items.Add(clickThroughItem);

        menu.Items.Add(new Separator());
        var opacityMenu = new MenuItem { Header = $"透明度 ({(int)Math.Round(_opacity * 100)}%)" };
        foreach (var preset in LivePinGeometry.OpacityPresets)
        {
            var pct = (int)Math.Round(preset * 100);
            var item = MenuItem($"{pct}%", (_, _) => SetOpacity(preset));
            item.IsCheckable = true;
            item.IsChecked = Math.Abs(_opacity - preset) < 0.04;
            opacityMenu.Items.Add(item);
        }
        menu.Items.Add(opacityMenu);
        menu.Items.Add(MenuItem("放大", (_, _) => ZoomBy(0.1)));
        menu.Items.Add(MenuItem("缩小", (_, _) => ZoomBy(-0.1)));
        menu.Items.Add(MenuItem("原始尺寸 (Ctrl+0)", (_, _) => ResetZoom()));

        menu.Items.Add(new Separator());
        menu.Items.Add(MenuItem("复制当前帧", (_, _) => CopyCurrentFrame()));
        menu.Items.Add(MenuItem("抓拍为静态贴图", (_, _) => SnapshotToStaticPin()));
        menu.Items.Add(new Separator());
        menu.Items.Add(MenuItem("关闭实时浮窗 (Esc)", (_, _) => Close()));
        return menu;
    }

    private static MenuItem MenuItem(string header, RoutedEventHandler handler, bool disabled = false)
    {
        var item = new MenuItem
        {
            Header = header,
            IsEnabled = !disabled
        };
        item.Click += handler;
        return item;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct Win32Rect
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }
}

/// <summary>
/// Owned translucent HUD overlay rendered cleanly above the Win32 DWM Thumbnail host window.
/// </summary>
internal sealed class LivePinHudWindow : Window
{
    private readonly Border _normalBar;
    private readonly Border _clickThroughPill;
    private readonly Ellipse _statusDot;
    private readonly TextBlock _titleText;
    private readonly WpfButton _keepAliveBtn;
    private readonly WpfButton _opacityBtn;
    private readonly WpfButton _ghostBtn;
    private readonly Border _toast;
    private readonly TextBlock _toastText;
    private readonly DispatcherTimer _toastTimer;
    private readonly Action _onBeginDrag;
    private ContextMenu? _activeContextMenu;
    private bool _allowClose;

    public bool IsContextMenuOpen => _activeContextMenu?.IsOpen == true;

    public LivePinHudWindow(
        string title,
        Action onToggleKeepAlive,
        Action onCycleOpacity,
        Action onToggleClickThrough,
        Action onJumpToSource,
        Action onClose,
        Action onBeginDrag)
    {
        _onBeginDrag = onBeginDrag;

        WindowStyle = WindowStyle.None;
        ResizeMode = ResizeMode.NoResize;
        ShowInTaskbar = false;
        ShowActivated = false;
        Topmost = true;
        AllowsTransparency = true;
        Background = WpfBrushes.Transparent;
        MinWidth = 1;
        MinHeight = 1;

        _statusDot = new Ellipse
        {
            Width = 7,
            Height = 7,
            Fill = NativeVisuals.Brush(56, 189, 248),
            Margin = new Thickness(0, 0, 6, 0),
            VerticalAlignment = VerticalAlignment.Center
        };

        _titleText = new TextBlock
        {
            Text = title,
            Foreground = NativeVisuals.Brush(241, 245, 249),
            FontFamily = NativeVisuals.ToolbarFont,
            FontSize = 11,
            FontWeight = FontWeights.Medium,
            TextTrimming = TextTrimming.CharacterEllipsis,
            VerticalAlignment = VerticalAlignment.Center
        };

        var dragHeader = new DockPanel
        {
            Background = WpfBrushes.Transparent,
            LastChildFill = true,
            Cursor = Cursors.SizeAll
        };
        DockPanel.SetDock(_statusDot, Dock.Left);
        dragHeader.Children.Add(_statusDot);
        dragHeader.Children.Add(_titleText);
        dragHeader.MouseLeftButtonDown += (_, args) =>
        {
            if (args.ClickCount >= 2)
            {
                onJumpToSource();
                return;
            }
            _onBeginDrag();
        };

        _keepAliveBtn = HudButton("⚡", "后台保活收纳 (2px 边缘保活)", onToggleKeepAlive, width: 24);
        _opacityBtn = HudButton("100%", "切换透明度 (Ctrl+滚轮微调)", onCycleOpacity, width: 38);
        _ghostBtn = HudButton("穿透", "开启/关闭鼠标穿透", onToggleClickThrough, width: 34);
        var jumpBtn = HudButton("↗", "跳回原窗口", onJumpToSource, width: 24);
        var closeBtn = HudButton("×", "关闭实时浮窗 (Esc)", onClose, width: 24);

        var actions = new StackPanel
        {
            Orientation = Orientation.Horizontal,
            VerticalAlignment = VerticalAlignment.Center
        };
        actions.Children.Add(_keepAliveBtn);
        actions.Children.Add(_opacityBtn);
        actions.Children.Add(_ghostBtn);
        actions.Children.Add(jumpBtn);
        actions.Children.Add(closeBtn);

        var barGrid = new Grid();
        barGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = new GridLength(1, GridUnitType.Star) });
        barGrid.ColumnDefinitions.Add(new ColumnDefinition { Width = GridLength.Auto });
        Grid.SetColumn(dragHeader, 0);
        Grid.SetColumn(actions, 1);
        barGrid.Children.Add(dragHeader);
        barGrid.Children.Add(actions);

        _normalBar = new Border
        {
            Background = NativeVisuals.Brush(225, 15, 23, 42),
            BorderBrush = NativeVisuals.Brush(110, 148, 163, 184),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(7),
            Padding = new Thickness(8, 2, 4, 2),
            Height = 28,
            VerticalAlignment = VerticalAlignment.Top,
            Child = barGrid
        };

        var unlockBtn = HudButton("穿透中 · 解锁", "点击退出鼠标穿透模式", onToggleClickThrough, width: 96);
        unlockBtn.Height = 22;
        unlockBtn.FontSize = 11;
        unlockBtn.Foreground = NativeVisuals.Brush(248, 250, 252);
        _clickThroughPill = new Border
        {
            Background = NativeVisuals.Brush(230, 15, 23, 42),
            BorderBrush = NativeVisuals.Brush(180, 56, 189, 248),
            BorderThickness = new Thickness(1),
            CornerRadius = new CornerRadius(12),
            Padding = new Thickness(4, 1, 4, 1),
            HorizontalAlignment = HorizontalAlignment.Right,
            VerticalAlignment = VerticalAlignment.Top,
            Visibility = Visibility.Collapsed,
            Child = unlockBtn
        };

        _toastText = new TextBlock
        {
            Foreground = WpfBrushes.White,
            FontFamily = NativeVisuals.ToolbarFont,
            FontSize = 11,
            Margin = new Thickness(8, 3, 8, 3)
        };
        _toast = new Border
        {
            Background = NativeVisuals.Brush(230, 15, 23, 42),
            CornerRadius = new CornerRadius(6),
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Top,
            Margin = new Thickness(0, 32, 0, 0),
            Visibility = Visibility.Collapsed,
            IsHitTestVisible = false,
            Child = _toastText
        };

        var root = new Grid();
        root.Children.Add(_normalBar);
        root.Children.Add(_clickThroughPill);
        root.Children.Add(_toast);
        Content = root;

        _toastTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(1600) };
        _toastTimer.Tick += (_, _) =>
        {
            _toastTimer.Stop();
            _toast.Visibility = Visibility.Collapsed;
        };

        SourceInitialized += (_, _) => NativeMethods.SetWindowNoActivate(this);
        Closing += (_, args) =>
        {
            if (!_allowClose)
            {
                args.Cancel = true;
                Hide();
            }
        };
    }

    public void ShowContextMenu(ContextMenu menu)
    {
        _activeContextMenu = menu;
        menu.Closed += (_, _) =>
        {
            if (ReferenceEquals(_activeContextMenu, menu))
            {
                _activeContextMenu = null;
            }
        };
        menu.Placement = System.Windows.Controls.Primitives.PlacementMode.MousePoint;
        menu.IsOpen = true;
    }

    public void UpdateState(bool keepAlive, double opacity, bool clickThrough)
    {
        _statusDot.Fill = keepAlive ? NativeVisuals.Brush(245, 158, 11) : NativeVisuals.Brush(56, 189, 248);
        _keepAliveBtn.Foreground = keepAlive ? NativeVisuals.Brush(251, 191, 36) : NativeVisuals.Brush(226, 232, 240);
        _keepAliveBtn.Background = keepAlive ? NativeVisuals.Brush(72, 245, 158, 11) : WpfBrushes.Transparent;
        _opacityBtn.Content = $"{(int)Math.Round(opacity * 100)}%";
        _normalBar.Visibility = clickThrough ? Visibility.Collapsed : Visibility.Visible;
        _clickThroughPill.Visibility = clickThrough ? Visibility.Visible : Visibility.Collapsed;
    }

    public void PositionForOwner(Int32Rect ownerRect, bool clickThrough)
    {
        var scale = NativeMethods.DpiScaleForPoint(ownerRect.X, ownerRect.Y);
        var scaleX = Math.Max(0.1, scale.ScaleX);
        var scaleY = Math.Max(0.1, scale.ScaleY);
        var marginPx = (int)Math.Round(6 * scaleX);
        var widthPx = clickThrough
            ? (int)Math.Round(116 * scaleX)
            : Math.Max((int)Math.Round(210 * scaleX), ownerRect.Width - marginPx * 2);
        var heightPx = (int)Math.Round(62 * scaleY);
        var x = clickThrough
            ? ownerRect.X + Math.Max(0, ownerRect.Width - widthPx - marginPx)
            : ownerRect.X + marginPx;
        var y = ownerRect.Y + (int)Math.Round(6 * scaleY);

        if (IsLoaded)
        {
            NativeMethods.PlaceWindowInPhysicalPixelsNoActivate(this, x, y, widthPx, heightPx);
        }
        else
        {
            Left = x / scaleX;
            Top = y / scaleY;
            Width = widthPx / scaleX;
            Height = heightPx / scaleY;
        }
    }

    public void ShowToast(string message)
    {
        _toastText.Text = message;
        _toast.Visibility = Visibility.Visible;
        _toastTimer.Stop();
        _toastTimer.Start();
    }

    public void CloseFromOwner()
    {
        _toastTimer.Stop();
        _allowClose = true;
        Close();
    }

    private static WpfButton HudButton(string label, string tooltip, Action onClick, double width)
    {
        var btn = new WpfButton
        {
            Content = label,
            ToolTip = tooltip,
            Width = width,
            Height = 22,
            Margin = new Thickness(2, 0, 0, 0),
            Padding = new Thickness(0),
            FontFamily = NativeVisuals.ToolbarFont,
            FontSize = label.Length > 1 ? 10.5 : 12,
            Foreground = NativeVisuals.Brush(226, 232, 240),
            Background = WpfBrushes.Transparent,
            BorderThickness = new Thickness(0),
            Cursor = Cursors.Hand,
            Focusable = false,
            Template = DarkHudButtonTemplate()
        };
        btn.Click += (_, _) => onClick();
        return btn;
    }

    private static ControlTemplate DarkHudButtonTemplate()
    {
        var template = new ControlTemplate(typeof(WpfButton));
        var border = new FrameworkElementFactory(typeof(Border));
        border.Name = "Chrome";
        border.SetValue(Border.CornerRadiusProperty, new CornerRadius(5));
        border.SetBinding(Border.BackgroundProperty, new System.Windows.Data.Binding(nameof(WpfButton.Background))
        {
            RelativeSource = new System.Windows.Data.RelativeSource(System.Windows.Data.RelativeSourceMode.TemplatedParent)
        });

        var presenter = new FrameworkElementFactory(typeof(ContentPresenter));
        presenter.SetValue(ContentPresenter.HorizontalAlignmentProperty, HorizontalAlignment.Center);
        presenter.SetValue(ContentPresenter.VerticalAlignmentProperty, VerticalAlignment.Center);
        border.AppendChild(presenter);
        template.VisualTree = border;

        var hover = new Trigger { Property = UIElement.IsMouseOverProperty, Value = true };
        hover.Setters.Add(new Setter(Border.BackgroundProperty, NativeVisuals.Brush(90, 148, 163, 184), "Chrome"));
        template.Triggers.Add(hover);

        var pressed = new Trigger { Property = System.Windows.Controls.Primitives.ButtonBase.IsPressedProperty, Value = true };
        pressed.Setters.Add(new Setter(Border.BackgroundProperty, NativeVisuals.Brush(140, 56, 189, 248), "Chrome"));
        template.Triggers.Add(pressed);

        return template;
    }
}
