using System.Collections.Concurrent;
using System.Collections.Specialized;
using System.Diagnostics;
using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Input;
using System.Windows.Interop;
using System.Windows.Media;
using System.Windows.Shapes;
using System.Windows.Threading;
using Microsoft.Win32;
using WpfBrushes = System.Windows.Media.Brushes;
using WpfButton = System.Windows.Controls.Button;
using WpfRectangle = System.Windows.Shapes.Rectangle;

namespace Fancun.CaptureHost;

/// <summary>
/// Manages an active regional screen recording session:
/// - Pre-record interactive 8-way resizable & draggable border (switches to WS_EX_TRANSPARENT click-through during recording)
/// - Floating WDA_EXCLUDEFROMCAPTURE control bar with zero-flicker in-place timer updates
/// - Optional 3-2-1 visual countdown overlay
/// - Global F9 (Start/Pause/Resume) & F10 (Stop & Save) hotkeys during session
/// - Dual-thread producer-consumer capture/encode pipeline + optional WASAPI system/mic AAC audio
/// </summary>
internal sealed class RegionRecordSession
{
    private const int HotKeyIdToggle = 0x5201;
    private const int HotKeyIdStop = 0x5202;

    private static RegionRecordSession? _active;

    private PixelRect _region;
    private readonly IReadOnlyList<PixelRect> _monitors;
    private readonly string _preferredSaveDir;
    private readonly RegionRecordBorderWindow _borderWindow;
    private readonly RegionRecordControlWindow _controlWindow;
    private readonly ManualResetEventSlim _stopSignal = new(false);

    private RegionRecordFormat _format = RegionRecordFormat.Mp4;
    private int _fps = RegionRecordPolicy.DefaultMp4Fps;
    private RegionRecordAudioMode _audioMode = RegionRecordAudioMode.None;
    private RegionRecordCursorMode _cursorMode = RegionRecordCursorMode.CursorAndRipple;
    private bool _useCountdown;

    private volatile bool _paused;
    private volatile bool _discard;
    private bool _countdownActive;
    private bool _recording;
    private bool _closed;
    private int _countdownRemaining;

    private RecordingClock? _clock;
    private Thread? _pipelineThread;
    private CountdownOverlayWindow? _countdownWindow;
    private readonly DispatcherTimer _countdownTimer;
    private readonly DispatcherTimer _clockTimer;

    private string _outputPath = "";
    private string? _audioNotice;
    private TimeSpan _recordedDuration;

    private RegionRecordSession(PixelRect region, IReadOnlyList<PixelRect> monitors, string preferredSaveDir)
    {
        _region = region;
        _monitors = monitors;
        _preferredSaveDir = preferredSaveDir;

        _borderWindow = new RegionRecordBorderWindow(region, monitors, HandleBorderRegionChanged);
        _controlWindow = new RegionRecordControlWindow(
            region,
            onToggleFormat: ToggleFormat,
            onCycleFps: CycleFps,
            onCycleAudio: CycleAudioMode,
            onCycleCursor: CycleCursorMode,
            onToggleCountdown: ToggleCountdown,
            onStart: RequestStartRecording,
            onCancelCountdown: CancelCountdownToReady,
            onTogglePause: TogglePause,
            onStopAndSave: StopAndSave,
            onDiscardOrCancel: DiscardAndClose,
            onOpenFile: OpenSavedFile,
            onOpenFolder: RevealSavedFile,
            onSaveAs: SaveAsCopy,
            onClose: CloseSession,
            onHotKeyToggle: HandleHotKeyToggle,
            onHotKeyStop: HandleHotKeyStop);

        _clockTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(200) };
        _clockTimer.Tick += (_, _) => UpdateClockDisplay();

        _countdownTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(1) };
        _countdownTimer.Tick += (_, _) => OnCountdownTick();
    }

    public static bool TryStart(PixelRect rawSelection, string preferredSaveDir, out string errorMessage)
    {
        if (_active != null && !_active._closed)
        {
            _active._controlWindow.Activate();
            errorMessage = "已有正在进行的区域录屏";
            return false;
        }

        var monitors = NativeMethods.MonitorBounds()
            .Select(m => new PixelRect(m.X, m.Y, m.Width, m.Height))
            .ToList();
        var normalized = RegionRecordPolicy.NormalizeEvenRect(rawSelection, monitors);
        if (normalized.Width < RegionRecordPolicy.MinRecordDimension || normalized.Height < RegionRecordPolicy.MinRecordDimension)
        {
            errorMessage = "录屏区域过小";
            return false;
        }

        var session = new RegionRecordSession(normalized, monitors, preferredSaveDir);
        _active = session;
        session.ShowReady();
        errorMessage = "";
        return true;
    }

    public static void StopAll()
    {
        _active?.DiscardAndClose();
    }

    private void ShowReady()
    {
        _borderWindow.SetMode(BorderMode.Ready);
        _borderWindow.Show();
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
        _controlWindow.Show();
        _controlWindow.RegisterSessionHotKeys();
        _controlWindow.Activate();
    }

    private void HandleBorderRegionChanged(PixelRect updated)
    {
        if (_recording || _countdownActive || _closed) return;
        _region = updated;
        _controlWindow.UpdateRegionPreview(updated);
    }

    private void ToggleFormat()
    {
        if (_recording || _countdownActive) return;
        _format = _format == RegionRecordFormat.Mp4 ? RegionRecordFormat.Gif : RegionRecordFormat.Mp4;
        _fps = _format == RegionRecordFormat.Gif ? RegionRecordPolicy.DefaultGifFps : RegionRecordPolicy.DefaultMp4Fps;
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void CycleFps()
    {
        if (_recording || _countdownActive) return;
        int[] presets = _format == RegionRecordFormat.Gif ? [12, 15, 10] : [30, 24, 15];
        var idx = Array.IndexOf(presets, _fps);
        _fps = presets[(idx + 1) % presets.Length];
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void CycleAudioMode()
    {
        if (_recording || _countdownActive || _format != RegionRecordFormat.Mp4) return;
        _audioMode = RegionRecordPolicy.NextAudioMode(_audioMode);
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void CycleCursorMode()
    {
        if (_recording || _countdownActive) return;
        _cursorMode = RegionRecordPolicy.NextCursorMode(_cursorMode);
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void ToggleCountdown()
    {
        if (_recording || _countdownActive) return;
        _useCountdown = !_useCountdown;
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void HandleHotKeyToggle()
    {
        if (_closed) return;
        if (_recording)
        {
            TogglePause();
        }
        else if (!_countdownActive)
        {
            RequestStartRecording();
        }
    }

    private void HandleHotKeyStop()
    {
        if (_closed) return;
        if (_recording)
        {
            StopAndSave();
        }
        else if (_countdownActive)
        {
            CancelCountdownToReady();
        }
    }

    private void RequestStartRecording()
    {
        if (_recording || _countdownActive || _closed) return;

        if (_useCountdown)
        {
            _countdownActive = true;
            _countdownRemaining = 3;
            _borderWindow.SetMode(BorderMode.Countdown);
            _controlWindow.SetCountdownState(_countdownRemaining);

            _countdownWindow?.CloseFromSession();
            _countdownWindow = new CountdownOverlayWindow(_region);
            _countdownWindow.SetNumber(_countdownRemaining);
            _countdownWindow.Show();

            _countdownTimer.Stop();
            _countdownTimer.Start();
            return;
        }

        BeginRecordingNow();
    }

    private void OnCountdownTick()
    {
        if (!_countdownActive || _closed)
        {
            _countdownTimer.Stop();
            return;
        }
        _countdownRemaining--;
        if (_countdownRemaining <= 0)
        {
            _countdownTimer.Stop();
            _countdownActive = false;
            _countdownWindow?.CloseFromSession();
            _countdownWindow = null;
            BeginRecordingNow();
            return;
        }
        _countdownWindow?.SetNumber(_countdownRemaining);
        _controlWindow.SetCountdownState(_countdownRemaining);
    }

    private void CancelCountdownToReady()
    {
        if (!_countdownActive || _closed) return;
        _countdownTimer.Stop();
        _countdownActive = false;
        _countdownWindow?.CloseFromSession();
        _countdownWindow = null;
        _borderWindow.SetMode(BorderMode.Ready);
        _controlWindow.SetReadyState(_region, _format, _fps, _audioMode, _cursorMode, _useCountdown);
    }

    private void BeginRecordingNow()
    {
        if (_recording || _closed) return;

        _region = RegionRecordPolicy.NormalizeEvenRect(_region, _monitors);
        _borderWindow.ApplyRegion(_region);

        try
        {
            _outputPath = RegionRecordPolicy.BuildOutputPath(_preferredSaveDir, _format);
            var dir = System.IO.Path.GetDirectoryName(_outputPath);
            if (!string.IsNullOrWhiteSpace(dir))
            {
                Directory.CreateDirectory(dir);
            }
        }
        catch (Exception ex)
        {
            _controlWindow.ShowError("无法创建保存目录: " + ex.Message);
            return;
        }

        _recording = true;
        _paused = false;
        _discard = false;
        _audioNotice = null;
        _recordedDuration = TimeSpan.Zero;
        _clock = new RecordingClock();
        _stopSignal.Reset();

        _borderWindow.SetMode(BorderMode.Recording);
        var effectiveAudio = _format == RegionRecordFormat.Mp4 ? _audioMode : RegionRecordAudioMode.None;
        _controlWindow.EnterRecordingUi(_format, _fps, effectiveAudio);
        _clockTimer.Start();

        var region = _region;
        var format = _format;
        var fps = _fps;
        var cursorMode = _cursorMode;
        var audioMode = effectiveAudio;
        var outputPath = _outputPath;
        var clock = _clock;

        _pipelineThread = new Thread(() => RunRecordingPipeline(outputPath, region, format, fps, cursorMode, audioMode, clock))
        {
            IsBackground = true,
            Name = "FancunRegionCapture",
            Priority = ThreadPriority.AboveNormal
        };
        _pipelineThread.Start();
    }

    private void TogglePause()
    {
        if (!_recording || _closed) return;
        _paused = !_paused;
        _clock?.SetPaused(_paused);
        _borderWindow.SetMode(_paused ? BorderMode.Paused : BorderMode.Recording);
        UpdateClockDisplay();
    }

    private void UpdateClockDisplay()
    {
        if (!_recording || _closed || _clock == null) return;
        _recordedDuration = TimeSpan.FromMilliseconds(_clock.ActiveMs);
        _controlWindow.UpdateRecordingUi(_paused, _recordedDuration, _audioNotice);
    }

    private void StopAndSave()
    {
        if (!_recording || _closed) return;
        _clockTimer.Stop();
        if (_clock != null)
        {
            _recordedDuration = TimeSpan.FromMilliseconds(_clock.ActiveMs);
        }
        _recording = false;
        _discard = false;
        _controlWindow.UnregisterSessionHotKeys();
        _borderWindow.Hide();
        _controlWindow.SetSavingState();
        _stopSignal.Set();
    }

    private void DiscardAndClose()
    {
        _countdownTimer.Stop();
        _countdownActive = false;
        _countdownWindow?.CloseFromSession();
        _countdownWindow = null;

        _clockTimer.Stop();
        _discard = true;
        _recording = false;
        _stopSignal.Set();

        if (_pipelineThread != null && _pipelineThread.IsAlive)
        {
            _pipelineThread.Join(TimeSpan.FromSeconds(2));
        }
        TryDeleteFile(_outputPath);
        CloseSession();
    }

    private void CloseSession()
    {
        if (_closed) return;
        _closed = true;
        _countdownTimer.Stop();
        _clockTimer.Stop();
        _stopSignal.Set();
        try { _countdownWindow?.CloseFromSession(); } catch { }
        _countdownWindow = null;
        try { _controlWindow.UnregisterSessionHotKeys(); } catch { }
        try { _borderWindow.CloseFromSession(); } catch { }
        try { _controlWindow.CloseFromSession(); } catch { }
        _stopSignal.Dispose();
        if (ReferenceEquals(_active, this))
        {
            _active = null;
        }
    }

    private readonly struct CapturedFrame
    {
        public readonly byte[] Buffer;
        public readonly long SampleTimeHns;
        public readonly long DurationHns;

        public CapturedFrame(byte[] buffer, long sampleTimeHns, long durationHns)
        {
            Buffer = buffer;
            SampleTimeHns = sampleTimeHns;
            DurationHns = durationHns;
        }
    }

    /// <summary>
    /// Dual-thread producer-consumer pipeline:
    /// - Producer (this thread): fixed-cadence BitBlt + cursor/ripple into pooled byte[] buffers.
    /// - Consumer (MTA thread): MediaFoundation H.264+AAC MP4 or Median-Cut Dirty-Rect GIF89a writer.
    /// - Audio (optional MTA thread): WASAPI loopback/mic 48kHz stereo PCM synchronized to RecordingClock.
    /// </summary>
    private void RunRecordingPipeline(
        string outputPath,
        PixelRect region,
        RegionRecordFormat format,
        int fps,
        RegionRecordCursorMode cursorMode,
        RegionRecordAudioMode audioMode,
        RecordingClock clock)
    {
        string? failure = null;
        var encodedFrames = 0;

        try
        {
            using var grabber = new ScreenRegionFrameGrabber(region);
            const int poolSize = 4;
            var freeBuffers = new ConcurrentBag<byte[]>();
            for (var i = 0; i < poolSize; i++)
            {
                freeBuffers.Add(new byte[grabber.ByteLength]);
            }

            using var queue = new BlockingCollection<CapturedFrame>(boundedCapacity: poolSize - 1);
            var encoderReady = new ManualResetEventSlim(false);
            string? encoderError = null;
            WasapiAudioCapturer? audioCapturer = null;

            var encoderThread = new Thread(() =>
            {
                MediaFoundationMp4Writer? mp4 = null;
                AnimatedGifWriter? gif = null;
                try
                {
                    if (format == RegionRecordFormat.Mp4)
                    {
                        var wantAudio = audioMode != RegionRecordAudioMode.None;
                        if (wantAudio)
                        {
                            if (WasapiAudioCapturer.TryCreate(audioMode, out audioCapturer, out var notice))
                            {
                                _audioNotice = notice;
                            }
                            else
                            {
                                _audioNotice = notice;
                                wantAudio = false;
                            }
                        }

                        mp4 = new MediaFoundationMp4Writer(outputPath, region.Width, region.Height, fps, enableAudio: wantAudio);
                        if (audioCapturer != null && mp4.AudioEnabled)
                        {
                            audioCapturer.Start(
                                getActiveTimeHns: () => clock.ActiveHns,
                                isPaused: () => _paused,
                                stopSignal: _stopSignal,
                                onPcmChunk: mp4.WriteAudioPcm);
                        }
                        else if (audioCapturer != null)
                        {
                            audioCapturer.Dispose();
                            audioCapturer = null;
                            _audioNotice = "AAC 编码器不可用，已切换为静音录制";
                        }
                    }
                    else
                    {
                        gif = new AnimatedGifWriter(outputPath, region.Width, region.Height);
                    }

                    encoderReady.Set();

                    foreach (var frame in queue.GetConsumingEnumerable())
                    {
                        try
                        {
                            if (!_discard)
                            {
                                if (mp4 != null)
                                {
                                    mp4.WriteFrame(frame.Buffer, frame.SampleTimeHns, frame.DurationHns);
                                }
                                else if (gif != null)
                                {
                                    var delayMs = (int)Math.Clamp(Math.Round(frame.DurationHns / 10_000.0), 20, 2000);
                                    gif.AddFrame(frame.Buffer, delayMs);
                                }
                                encodedFrames++;
                            }
                        }
                        finally
                        {
                            freeBuffers.Add(frame.Buffer);
                        }
                    }

                    audioCapturer?.Stop();
                    if (!_discard && encodedFrames > 0)
                    {
                        mp4?.Complete();
                        gif?.Complete();
                    }
                }
                catch (Exception ex)
                {
                    encoderError = ex.Message;
                    encoderReady.Set();
                }
                finally
                {
                    audioCapturer?.Dispose();
                    mp4?.Dispose();
                    gif?.Dispose();
                }
            })
            {
                IsBackground = true,
                Name = "FancunRegionEncoder",
                Priority = ThreadPriority.Normal
            };
            encoderThread.SetApartmentState(ApartmentState.MTA);
            encoderThread.Start();

            encoderReady.Wait();
            if (!string.IsNullOrWhiteSpace(encoderError))
            {
                queue.CompleteAdding();
                encoderThread.Join(TimeSpan.FromSeconds(2));
                throw new InvalidOperationException(encoderError);
            }

            var frameIntervalMs = 1000.0 / Math.Max(1, fps);
            var frameDurationHns = (long)Math.Round(10_000_000.0 / Math.Max(1, fps));
            long lastSampleTimeHns = -1;
            double nextTickAtMs = 0;
            bool wasPaused = false;

            while (!_stopSignal.IsSet && string.IsNullOrWhiteSpace(encoderError))
            {
                if (_paused)
                {
                    if (!wasPaused)
                    {
                        wasPaused = true;
                        grabber.ResetRipples();
                    }
                    _stopSignal.Wait(30);
                    continue;
                }

                if (wasPaused)
                {
                    wasPaused = false;
                    nextTickAtMs = clock.ActiveMs;
                }

                var activeMs = clock.ActiveMs;
                var sampleTimeHns = clock.ActiveHns;
                if (sampleTimeHns <= lastSampleTimeHns)
                {
                    sampleTimeHns = lastSampleTimeHns + 10_000;
                }

                if (freeBuffers.TryTake(out var buffer))
                {
                    if (grabber.CaptureInto(buffer, cursorMode))
                    {
                        var durationHns = lastSampleTimeHns < 0
                            ? frameDurationHns
                            : Math.Clamp(sampleTimeHns - lastSampleTimeHns, 10_000, frameDurationHns * 4);
                        var item = new CapturedFrame(buffer, sampleTimeHns, durationHns);
                        if (!queue.TryAdd(item))
                        {
                            // Encoder momentarily saturated — drop cleanly without stalling capture cadence.
                            freeBuffers.Add(buffer);
                        }
                        else
                        {
                            lastSampleTimeHns = sampleTimeHns;
                        }
                    }
                    else
                    {
                        freeBuffers.Add(buffer);
                    }
                }

                nextTickAtMs = Math.Max(activeMs + 1.0, nextTickAtMs + frameIntervalMs);
                var waitMs = (int)Math.Floor(nextTickAtMs - clock.ActiveMs);
                if (waitMs > 0)
                {
                    _stopSignal.Wait(Math.Min(waitMs, 80));
                }
            }

            queue.CompleteAdding();
            encoderThread.Join(TimeSpan.FromSeconds(15));
            if (!string.IsNullOrWhiteSpace(encoderError))
            {
                failure = encoderError;
            }
        }
        catch (Exception ex)
        {
            failure = ex.Message;
        }

        if (_discard)
        {
            TryDeleteFile(outputPath);
            return;
        }

        _controlWindow.Dispatcher.BeginInvoke(() =>
        {
            if (_closed) return;
            if (!string.IsNullOrWhiteSpace(failure))
            {
                TryDeleteFile(outputPath);
                _controlWindow.ShowError("录屏保存失败: " + failure);
                return;
            }
            if (encodedFrames == 0 || !File.Exists(outputPath))
            {
                TryDeleteFile(outputPath);
                _controlWindow.ShowError("未捕获到有效画面");
                return;
            }

            var fileSize = new FileInfo(outputPath).Length;
            var copied = TryCopyFileToClipboard(outputPath);
            _controlWindow.SetDoneState(outputPath, fileSize, _recordedDuration, copied, _audioNotice);
        });
    }

    private static bool TryCopyFileToClipboard(string path)
    {
        for (var attempt = 0; attempt < 5; attempt++)
        {
            try
            {
                var files = new StringCollection { path };
                Clipboard.SetFileDropList(files);
                return true;
            }
            catch
            {
                Thread.Sleep(25);
            }
        }
        return false;
    }

    private void OpenSavedFile()
    {
        if (string.IsNullOrWhiteSpace(_outputPath) || !File.Exists(_outputPath)) return;
        try
        {
            Process.Start(new ProcessStartInfo(_outputPath) { UseShellExecute = true });
        }
        catch { }
    }

    private void RevealSavedFile()
    {
        if (string.IsNullOrWhiteSpace(_outputPath) || !File.Exists(_outputPath)) return;
        try
        {
            Process.Start(new ProcessStartInfo("explorer.exe", $"/select,\"{_outputPath}\"") { UseShellExecute = true });
        }
        catch { }
    }

    private void SaveAsCopy()
    {
        if (string.IsNullOrWhiteSpace(_outputPath) || !File.Exists(_outputPath)) return;
        var isGif = _outputPath.EndsWith(".gif", StringComparison.OrdinalIgnoreCase);
        var dialog = new SaveFileDialog
        {
            Title = "另存录屏",
            Filter = isGif ? "GIF 动图|*.gif" : "MP4 视频|*.mp4",
            FileName = System.IO.Path.GetFileName(_outputPath),
            AddExtension = true,
            DefaultExt = isGif ? ".gif" : ".mp4"
        };
        if (dialog.ShowDialog(_controlWindow) != true)
        {
            return;
        }
        try
        {
            File.Copy(_outputPath, dialog.FileName, overwrite: true);
            _outputPath = dialog.FileName;
            _ = TryCopyFileToClipboard(_outputPath);
            _controlWindow.ShowStatusHint("已另存并复制");
        }
        catch (Exception ex)
        {
            _controlWindow.ShowError("另存失败: " + ex.Message);
        }
    }

    private static void TryDeleteFile(string path)
    {
        if (string.IsNullOrWhiteSpace(path)) return;
        try
        {
            if (File.Exists(path)) File.Delete(path);
        }
        catch { }
    }

    private sealed class RecordingClock
    {
        private readonly object _lock = new();
        private readonly Stopwatch _sw = Stopwatch.StartNew();
        private long _pausedTicks;
        private long _pauseStartTicks;
        private bool _isPaused;

        public void SetPaused(bool paused)
        {
            lock (_lock)
            {
                if (paused == _isPaused) return;
                if (paused)
                {
                    _isPaused = true;
                    _pauseStartTicks = _sw.ElapsedTicks;
                }
                else
                {
                    _pausedTicks += Math.Max(0, _sw.ElapsedTicks - _pauseStartTicks);
                    _isPaused = false;
                }
            }
        }

        public long ActiveTicks
        {
            get
            {
                lock (_lock)
                {
                    var now = _sw.ElapsedTicks;
                    var extraPaused = _isPaused ? Math.Max(0, now - _pauseStartTicks) : 0;
                    return Math.Max(0, now - _pausedTicks - extraPaused);
                }
            }
        }

        public long ActiveHns => (long)(ActiveTicks * (10_000_000.0 / Stopwatch.Frequency));
        public double ActiveMs => ActiveTicks * 1000.0 / Stopwatch.Frequency;
    }

    private enum BorderMode
    {
        Ready,
        Countdown,
        Recording,
        Paused
    }

    private enum DragHandle
    {
        None,
        Move,
        TopLeft,
        Top,
        TopRight,
        Right,
        BottomRight,
        Bottom,
        BottomLeft,
        Left
    }

    /// <summary>
    /// Border overlay around the capture region.
    /// In Ready mode, allows dragging edges or 8 corner/midpoint handles to fine-tune the capture area
    /// (interior remains transparent/unfilled so clicks inside still reach the target app).
    /// In Countdown/Recording/Paused mode, switches to full WS_EX_TRANSPARENT click-through.
    /// </summary>
    private sealed class RegionRecordBorderWindow : Window
    {
        private const int OuterPadPx = 6;
        private readonly IReadOnlyList<PixelRect> _monitors;
        private readonly Action<PixelRect> _onRegionChanged;
        private readonly Canvas _canvas;
        private readonly WpfRectangle _frame;
        private readonly List<FrameworkElement> _interactiveVisuals = new(13);
        private readonly Border _topEdgeHit;
        private readonly Border _bottomEdgeHit;
        private readonly Border _leftEdgeHit;
        private readonly Border _rightEdgeHit;
        private readonly Border[] _handles = new Border[8];

        private PixelRect _region;
        private BorderMode _mode = BorderMode.Ready;
        private DragHandle _activeDrag = DragHandle.None;
        private NativeMethods.POINT _dragStartCursor;
        private PixelRect _dragStartRegion;
        private bool _sourceReady;
        private bool _allowClose;

        public RegionRecordBorderWindow(PixelRect region, IReadOnlyList<PixelRect> monitors, Action<PixelRect> onRegionChanged)
        {
            _region = region;
            _monitors = monitors;
            _onRegionChanged = onRegionChanged;

            WindowStyle = WindowStyle.None;
            ResizeMode = ResizeMode.NoResize;
            ShowInTaskbar = false;
            ShowActivated = false;
            Topmost = true;
            AllowsTransparency = true;
            Background = WpfBrushes.Transparent;

            _canvas = new Canvas { Background = null };

            _frame = new WpfRectangle
            {
                StrokeThickness = 2,
                Fill = null, // null fill ensures interior clicks pass straight through in WPF!
                IsHitTestVisible = false,
                SnapsToDevicePixels = true
            };
            _canvas.Children.Add(_frame);

            // Invisible edge hit strips (drag edge to move region cleanly)
            _topEdgeHit = CreateEdgeHit(Cursors.SizeAll, DragHandle.Move);
            _bottomEdgeHit = CreateEdgeHit(Cursors.SizeAll, DragHandle.Move);
            _leftEdgeHit = CreateEdgeHit(Cursors.SizeAll, DragHandle.Move);
            _rightEdgeHit = CreateEdgeHit(Cursors.SizeAll, DragHandle.Move);

            // 8 resize handles (NW, N, NE, E, SE, S, SW, W)
            (DragHandle Handle, Cursor Cursor)[] handleSpecs =
            [
                (DragHandle.TopLeft, Cursors.SizeNWSE),
                (DragHandle.Top, Cursors.SizeNS),
                (DragHandle.TopRight, Cursors.SizeNESW),
                (DragHandle.Right, Cursors.SizeWE),
                (DragHandle.BottomRight, Cursors.SizeNWSE),
                (DragHandle.Bottom, Cursors.SizeNS),
                (DragHandle.BottomLeft, Cursors.SizeNESW),
                (DragHandle.Left, Cursors.SizeWE)
            ];
            for (var i = 0; i < 8; i++)
            {
                _handles[i] = CreateResizeHandle(handleSpecs[i].Handle, handleSpecs[i].Cursor);
            }

            Content = _canvas;
            ApplyRegion(region);

            MouseMove += OnBorderMouseMove;
            MouseLeftButtonUp += OnBorderMouseUp;
            LostMouseCapture += (_, _) => _activeDrag = DragHandle.None;

            SourceInitialized += (_, _) =>
            {
                _sourceReady = true;
                NativeMethods.SetWindowExcludeFromCapture(this);
                ApplyWindowStyleForMode();
                ApplyRegion(_region);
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

        private Border CreateEdgeHit(Cursor cursor, DragHandle handle)
        {
            // Non-zero alpha (2/255) ensures WS_EX_LAYERED hit-testing catches edge drags
            // while remaining visually invisible; interior stays alpha=0 click-through.
            var strip = new Border
            {
                Background = NativeVisuals.Brush(2, 56, 189, 248),
                Cursor = cursor
            };
            strip.MouseLeftButtonDown += (_, args) => BeginDrag(handle, args);
            _canvas.Children.Add(strip);
            _interactiveVisuals.Add(strip);
            return strip;
        }

        private Border CreateResizeHandle(DragHandle handle, Cursor cursor)
        {
            var knob = new Border
            {
                Width = 9,
                Height = 9,
                CornerRadius = new CornerRadius(2),
                Background = NativeVisuals.Brush(56, 189, 248),
                BorderBrush = NativeVisuals.Brush(15, 23, 42),
                BorderThickness = new Thickness(1.2),
                Cursor = cursor
            };
            knob.MouseLeftButtonDown += (_, args) => BeginDrag(handle, args);
            _canvas.Children.Add(knob);
            _interactiveVisuals.Add(knob);
            return knob;
        }

        private void BeginDrag(DragHandle handle, MouseButtonEventArgs args)
        {
            if (_mode != BorderMode.Ready) return;
            _activeDrag = handle;
            _dragStartCursor = NativeMethods.CursorPos();
            _dragStartRegion = _region;
            CaptureMouse();
            args.Handled = true;
        }

        private void OnBorderMouseMove(object sender, MouseEventArgs e)
        {
            if (_activeDrag == DragHandle.None || _mode != BorderMode.Ready) return;
            if (e.LeftButton != MouseButtonState.Pressed)
            {
                EndDrag();
                return;
            }

            var now = NativeMethods.CursorPos();
            var dx = now.X - _dragStartCursor.X;
            var dy = now.Y - _dragStartCursor.Y;

            var left = _dragStartRegion.X;
            var top = _dragStartRegion.Y;
            var right = _dragStartRegion.Right;
            var bottom = _dragStartRegion.Bottom;
            const int minDim = 32;

            switch (_activeDrag)
            {
                case DragHandle.Move:
                    left += dx;
                    right += dx;
                    top += dy;
                    bottom += dy;
                    break;
                case DragHandle.TopLeft:
                    left = Math.Min(right - minDim, left + dx);
                    top = Math.Min(bottom - minDim, top + dy);
                    break;
                case DragHandle.Top:
                    top = Math.Min(bottom - minDim, top + dy);
                    break;
                case DragHandle.TopRight:
                    right = Math.Max(left + minDim, right + dx);
                    top = Math.Min(bottom - minDim, top + dy);
                    break;
                case DragHandle.Right:
                    right = Math.Max(left + minDim, right + dx);
                    break;
                case DragHandle.BottomRight:
                    right = Math.Max(left + minDim, right + dx);
                    bottom = Math.Max(top + minDim, bottom + dy);
                    break;
                case DragHandle.Bottom:
                    bottom = Math.Max(top + minDim, bottom + dy);
                    break;
                case DragHandle.BottomLeft:
                    left = Math.Min(right - minDim, left + dx);
                    bottom = Math.Max(top + minDim, bottom + dy);
                    break;
                case DragHandle.Left:
                    left = Math.Min(right - minDim, left + dx);
                    break;
            }

            var candidate = new PixelRect(left, top, right - left, bottom - top);
            var normalized = RegionRecordPolicy.NormalizeEvenRect(candidate, _monitors);
            if (!normalized.Equals(_region))
            {
                ApplyRegion(normalized);
                _onRegionChanged(normalized);
            }
        }

        private void OnBorderMouseUp(object sender, MouseButtonEventArgs e)
        {
            EndDrag();
        }

        private void EndDrag()
        {
            if (_activeDrag == DragHandle.None) return;
            _activeDrag = DragHandle.None;
            if (IsMouseCaptured) ReleaseMouseCapture();
        }

        public void ApplyRegion(PixelRect region)
        {
            _region = region;
            var outer = new PixelRect(
                region.X - OuterPadPx,
                region.Y - OuterPadPx,
                region.Width + OuterPadPx * 2,
                region.Height + OuterPadPx * 2);

            var scale = NativeMethods.DpiScaleForPoint(region.X + region.Width / 2, region.Y + region.Height / 2);
            var sx = Math.Max(0.1, scale.ScaleX);
            var sy = Math.Max(0.1, scale.ScaleY);

            var dipW = outer.Width / sx;
            var dipH = outer.Height / sy;
            var padX = OuterPadPx / sx;
            var padY = OuterPadPx / sy;

            Left = outer.X / sx;
            Top = outer.Y / sy;
            Width = dipW;
            Height = dipH;

            if (_sourceReady)
            {
                NativeMethods.PlaceWindowInPhysicalPixelsNoActivate(this, outer.X, outer.Y, outer.Width, outer.Height);
            }

            var frameLeft = Math.Max(0, padX - 2);
            var frameTop = Math.Max(0, padY - 2);
            var frameW = Math.Max(4, dipW - frameLeft * 2);
            var frameH = Math.Max(4, dipH - frameTop * 2);

            Canvas.SetLeft(_frame, frameLeft);
            Canvas.SetTop(_frame, frameTop);
            _frame.Width = frameW;
            _frame.Height = frameH;

            // Layout edge hit strips (8 dip thick along border)
            const double hitThick = 8.0;
            Canvas.SetLeft(_topEdgeHit, frameLeft);
            Canvas.SetTop(_topEdgeHit, Math.Max(0, frameTop - 3));
            _topEdgeHit.Width = frameW;
            _topEdgeHit.Height = hitThick;

            Canvas.SetLeft(_bottomEdgeHit, frameLeft);
            Canvas.SetTop(_bottomEdgeHit, Math.Max(0, frameTop + frameH - hitThick + 3));
            _bottomEdgeHit.Width = frameW;
            _bottomEdgeHit.Height = hitThick;

            Canvas.SetLeft(_leftEdgeHit, Math.Max(0, frameLeft - 3));
            Canvas.SetTop(_leftEdgeHit, frameTop);
            _leftEdgeHit.Width = hitThick;
            _leftEdgeHit.Height = frameH;

            Canvas.SetLeft(_rightEdgeHit, Math.Max(0, frameLeft + frameW - hitThick + 3));
            Canvas.SetTop(_rightEdgeHit, frameTop);
            _rightEdgeHit.Width = hitThick;
            _rightEdgeHit.Height = frameH;

            // Layout 8 handles centered on frame perimeter
            var midX = frameLeft + frameW / 2.0;
            var midY = frameTop + frameH / 2.0;
            var rightX = frameLeft + frameW;
            var bottomY = frameTop + frameH;
            (double X, double Y)[] pts =
            [
                (frameLeft, frameTop),
                (midX, frameTop),
                (rightX, frameTop),
                (rightX, midY),
                (rightX, bottomY),
                (midX, bottomY),
                (frameLeft, bottomY),
                (frameLeft, midY)
            ];
            for (var i = 0; i < 8; i++)
            {
                Canvas.SetLeft(_handles[i], pts[i].X - 4.5);
                Canvas.SetTop(_handles[i], pts[i].Y - 4.5);
            }
        }

        public void SetMode(BorderMode mode)
        {
            _mode = mode;
            if (mode != BorderMode.Ready)
            {
                EndDrag();
            }

            switch (mode)
            {
                case BorderMode.Ready:
                    _frame.Stroke = NativeVisuals.Brush(56, 189, 248);
                    _frame.StrokeDashArray = [6, 3];
                    break;
                case BorderMode.Countdown:
                    _frame.Stroke = NativeVisuals.Brush(56, 189, 248);
                    _frame.StrokeDashArray = null;
                    break;
                case BorderMode.Recording:
                    _frame.Stroke = NativeVisuals.Brush(239, 68, 68);
                    _frame.StrokeDashArray = null;
                    break;
                case BorderMode.Paused:
                    _frame.Stroke = NativeVisuals.Brush(245, 158, 11);
                    _frame.StrokeDashArray = [5, 4];
                    break;
            }

            var interactive = mode == BorderMode.Ready;
            IsHitTestVisible = interactive;
            var vis = interactive ? Visibility.Visible : Visibility.Collapsed;
            foreach (var elem in _interactiveVisuals)
            {
                elem.Visibility = vis;
            }
            ApplyWindowStyleForMode();
        }

        private void ApplyWindowStyleForMode()
        {
            if (!_sourceReady) return;
            if (_mode == BorderMode.Ready)
            {
                NativeMethods.SetWindowInteractiveOverlay(this);
            }
            else
            {
                NativeMethods.SetWindowClickThroughOverlay(this);
            }
        }

        public void CloseFromSession()
        {
            _allowClose = true;
            Close();
        }
    }

    /// <summary>
    /// Click-through centered 3-2-1 countdown badge excluded from capture.
    /// </summary>
    private sealed class CountdownOverlayWindow : Window
    {
        private readonly TextBlock _digitText;
        private readonly PixelRect _region;
        private bool _allowClose;

        public CountdownOverlayWindow(PixelRect region)
        {
            _region = region;
            WindowStyle = WindowStyle.None;
            ResizeMode = ResizeMode.NoResize;
            ShowInTaskbar = false;
            ShowActivated = false;
            Topmost = true;
            AllowsTransparency = true;
            Background = WpfBrushes.Transparent;
            IsHitTestVisible = false;
            Width = 104;
            Height = 104;

            _digitText = new TextBlock
            {
                Text = "3",
                Foreground = WpfBrushes.White,
                FontFamily = new FontFamily("Segoe UI"),
                FontSize = 46,
                FontWeight = FontWeights.Bold,
                HorizontalAlignment = HorizontalAlignment.Center,
                VerticalAlignment = VerticalAlignment.Center
            };

            Content = new Border
            {
                Width = 88,
                Height = 88,
                CornerRadius = new CornerRadius(44),
                Background = NativeVisuals.Brush(225, 15, 23, 42),
                BorderBrush = NativeVisuals.Brush(56, 189, 248),
                BorderThickness = new Thickness(3),
                Effect = NativeVisuals.Shadow(100, 18, 4),
                Child = _digitText
            };

            var scale = NativeMethods.DpiScaleForPoint(region.X + region.Width / 2, region.Y + region.Height / 2);
            var sx = Math.Max(0.1, scale.ScaleX);
            var sy = Math.Max(0.1, scale.ScaleY);
            Left = (region.X + region.Width / 2.0) / sx - Width / 2.0;
            Top = (region.Y + region.Height / 2.0) / sy - Height / 2.0;

            SourceInitialized += (_, _) =>
            {
                NativeMethods.SetWindowClickThroughOverlay(this);
                NativeMethods.SetWindowExcludeFromCapture(this);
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

        public void SetNumber(int n)
        {
            _digitText.Text = n.ToString();
        }

        public void CloseFromSession()
        {
            _allowClose = true;
            Close();
        }
    }

    private sealed class RegionRecordControlWindow : Window
    {
        private PixelRect _region;
        private readonly StackPanel _contentPanel;
        private readonly Action _onToggleFormat;
        private readonly Action _onCycleFps;
        private readonly Action _onCycleAudio;
        private readonly Action _onCycleCursor;
        private readonly Action _onToggleCountdown;
        private readonly Action _onStart;
        private readonly Action _onCancelCountdown;
        private readonly Action _onTogglePause;
        private readonly Action _onStopAndSave;
        private readonly Action _onDiscardOrCancel;
        private readonly Action _onOpenFile;
        private readonly Action _onOpenFolder;
        private readonly Action _onSaveAs;
        private readonly Action _onClose;
        private readonly Action _onHotKeyToggle;
        private readonly Action _onHotKeyStop;
        private readonly DispatcherTimer _autoDismissTimer;

        private bool _inReadyState = true;
        private bool _inCountdownState;
        private bool _userDragged;
        private bool _allowClose;
        private bool _hotKeysRegistered;
        private HwndSource? _hwndSource;

        // Cached controls mutated in-place (prevents 200ms timer from rebuilding buttons!)
        private TextBlock? _sizeLabel;
        private Ellipse? _recDot;
        private TextBlock? _clockText;
        private TextBlock? _recordingTag;
        private WpfButton? _pauseButton;
        private string _baseRecordingTag = "";
        private TextBlock? _statusText;

        public RegionRecordControlWindow(
            PixelRect region,
            Action onToggleFormat,
            Action onCycleFps,
            Action onCycleAudio,
            Action onCycleCursor,
            Action onToggleCountdown,
            Action onStart,
            Action onCancelCountdown,
            Action onTogglePause,
            Action onStopAndSave,
            Action onDiscardOrCancel,
            Action onOpenFile,
            Action onOpenFolder,
            Action onSaveAs,
            Action onClose,
            Action onHotKeyToggle,
            Action onHotKeyStop)
        {
            _region = region;
            _onToggleFormat = onToggleFormat;
            _onCycleFps = onCycleFps;
            _onCycleAudio = onCycleAudio;
            _onCycleCursor = onCycleCursor;
            _onToggleCountdown = onToggleCountdown;
            _onStart = onStart;
            _onCancelCountdown = onCancelCountdown;
            _onTogglePause = onTogglePause;
            _onStopAndSave = onStopAndSave;
            _onDiscardOrCancel = onDiscardOrCancel;
            _onOpenFile = onOpenFile;
            _onOpenFolder = onOpenFolder;
            _onSaveAs = onSaveAs;
            _onClose = onClose;
            _onHotKeyToggle = onHotKeyToggle;
            _onHotKeyStop = onHotKeyStop;

            Title = "区域录屏";
            WindowStyle = WindowStyle.None;
            ResizeMode = ResizeMode.NoResize;
            ShowInTaskbar = false;
            Topmost = true;
            AllowsTransparency = true;
            Background = WpfBrushes.Transparent;
            SizeToContent = SizeToContent.WidthAndHeight;

            _contentPanel = new StackPanel
            {
                Orientation = Orientation.Horizontal,
                VerticalAlignment = VerticalAlignment.Center
            };

            var chrome = new Border
            {
                Background = NativeVisuals.Brush(238, 15, 23, 42),
                BorderBrush = NativeVisuals.Brush(120, 148, 163, 184),
                BorderThickness = new Thickness(1),
                CornerRadius = new CornerRadius(10),
                Padding = new Thickness(10, 6, 8, 6),
                Margin = new Thickness(8),
                Effect = NativeVisuals.Shadow(90, 20, 6),
                Child = _contentPanel
            };
            chrome.MouseLeftButtonDown += (_, args) =>
            {
                if (args.OriginalSource is DependencyObject dep && FindAncestorButton(dep) != null)
                {
                    return;
                }
                try { DragMove(); } catch { }
            };
            Content = chrome;

            _autoDismissTimer = new DispatcherTimer { Interval = TimeSpan.FromSeconds(8) };
            _autoDismissTimer.Tick += (_, _) =>
            {
                if (IsMouseOver) return;
                _autoDismissTimer.Stop();
                _onClose();
            };

            SourceInitialized += (_, _) =>
            {
                NativeMethods.SetWindowExcludeFromCapture(this);
                var hwnd = new WindowInteropHelper(this).Handle;
                _hwndSource = HwndSource.FromHwnd(hwnd);
                _hwndSource?.AddHook(WndProcHook);
            };
            Loaded += (_, _) => DockNearRegion();
            SizeChanged += (_, _) =>
            {
                if (IsLoaded && !_userDragged) DockNearRegion();
            };
            LocationChanged += (_, _) =>
            {
                if (IsLoaded && Mouse.LeftButton == MouseButtonState.Pressed)
                {
                    _userDragged = true;
                }
            };
            PreviewKeyDown += HandleKeyDown;
            Closing += (_, args) =>
            {
                if (!_allowClose)
                {
                    args.Cancel = true;
                    _onDiscardOrCancel();
                }
            };
        }

        public void RegisterSessionHotKeys()
        {
            if (_hotKeysRegistered) return;
            var hwnd = new WindowInteropHelper(this).Handle;
            if (hwnd == IntPtr.Zero) return;
            var ok1 = NativeMethods.TryRegisterGlobalHotKey(hwnd, HotKeyIdToggle, 0, NativeMethods.VkF9);
            var ok2 = NativeMethods.TryRegisterGlobalHotKey(hwnd, HotKeyIdStop, 0, NativeMethods.VkF10);
            _hotKeysRegistered = ok1 || ok2;
        }

        public void UnregisterSessionHotKeys()
        {
            if (!_hotKeysRegistered) return;
            _hotKeysRegistered = false;
            var hwnd = new WindowInteropHelper(this).Handle;
            NativeMethods.TryUnregisterGlobalHotKey(hwnd, HotKeyIdToggle);
            NativeMethods.TryUnregisterGlobalHotKey(hwnd, HotKeyIdStop);
        }

        private IntPtr WndProcHook(IntPtr hwnd, int msg, IntPtr wParam, IntPtr lParam, ref bool handled)
        {
            if (msg == NativeMethods.WmHotkey)
            {
                var id = wParam.ToInt32();
                if (id == HotKeyIdToggle)
                {
                    handled = true;
                    _onHotKeyToggle();
                }
                else if (id == HotKeyIdStop)
                {
                    handled = true;
                    _onHotKeyStop();
                }
            }
            return IntPtr.Zero;
        }

        public void UpdateRegionPreview(PixelRect region)
        {
            _region = region;
            if (_sizeLabel != null)
            {
                _sizeLabel.Text = $"{region.Width}×{region.Height}";
            }
            if (!_userDragged)
            {
                DockNearRegion();
            }
        }

        public void SetReadyState(
            PixelRect region,
            RegionRecordFormat format,
            int fps,
            RegionRecordAudioMode audioMode,
            RegionRecordCursorMode cursorMode,
            bool useCountdown)
        {
            _region = region;
            _inReadyState = true;
            _inCountdownState = false;
            _autoDismissTimer.Stop();
            _contentPanel.Children.Clear();

            _sizeLabel = PillLabel($"{region.Width}×{region.Height}", NativeVisuals.Brush(148, 163, 184));
            _sizeLabel.ToolTip = "拖动虚线边框或 8 个手柄可微调录制区域";
            _contentPanel.Children.Add(_sizeLabel);

            _contentPanel.Children.Add(ActionPill(format == RegionRecordFormat.Mp4 ? "MP4" : "GIF", "切换录制格式 (MP4 / GIF)", _onToggleFormat));
            _contentPanel.Children.Add(ActionPill($"{fps}fps", "切换录制帧率", _onCycleFps));

            if (format == RegionRecordFormat.Mp4)
            {
                var audioActive = audioMode != RegionRecordAudioMode.None;
                var audioBtn = ActionPill(
                    RegionRecordPolicy.FormatAudioLabel(audioMode),
                    "切换音频源 (静音 / 系统声 / 麦克风 / 系统+麦)",
                    _onCycleAudio);
                if (audioActive)
                {
                    audioBtn.Background = NativeVisuals.Brush(90, 56, 189, 248);
                }
                _contentPanel.Children.Add(audioBtn);
            }

            _contentPanel.Children.Add(ActionPill(
                RegionRecordPolicy.FormatCursorLabel(cursorMode),
                "切换指针与点击波纹 (光标+波纹 / 仅光标 / 无光标)",
                _onCycleCursor));

            var cdBtn = ActionPill(
                useCountdown ? "倒计时 3s" : "倒计时 关",
                "开关录制前 3-2-1 倒计时",
                _onToggleCountdown);
            if (useCountdown)
            {
                cdBtn.Background = NativeVisuals.Brush(90, 56, 189, 248);
            }
            _contentPanel.Children.Add(cdBtn);

            _contentPanel.Children.Add(PrimaryPill("● 开始 (F9)", "开始录制 (Enter / Space / F9)", NativeVisuals.Brush(220, 38, 38), _onStart));
            _contentPanel.Children.Add(ActionPill("×", "取消 (Esc)", _onDiscardOrCancel));
        }

        public void SetCountdownState(int remainingSeconds)
        {
            _inReadyState = false;
            _inCountdownState = true;
            _autoDismissTimer.Stop();
            _contentPanel.Children.Clear();

            _contentPanel.Children.Add(PillLabel($"准备录制 · {remainingSeconds}s", NativeVisuals.Brush(125, 211, 252)));
            _contentPanel.Children.Add(ActionPill("取消 (Esc)", "取消倒计时并返回调整", _onCancelCountdown));
        }

        public void EnterRecordingUi(RegionRecordFormat format, int fps, RegionRecordAudioMode audioMode)
        {
            _inReadyState = false;
            _inCountdownState = false;
            _autoDismissTimer.Stop();
            _contentPanel.Children.Clear();

            _recDot = new Ellipse
            {
                Width = 9,
                Height = 9,
                Fill = NativeVisuals.Brush(239, 68, 68),
                Margin = new Thickness(0, 0, 6, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            _contentPanel.Children.Add(_recDot);

            _clockText = new TextBlock
            {
                Text = "00:00",
                Foreground = WpfBrushes.White,
                FontFamily = new FontFamily("Consolas, Segoe UI"),
                FontSize = 13,
                FontWeight = FontWeights.SemiBold,
                Margin = new Thickness(0, 0, 8, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
            _contentPanel.Children.Add(_clockText);

            var audioSuffix = format == RegionRecordFormat.Mp4 && audioMode != RegionRecordAudioMode.None
                ? " · " + RegionRecordPolicy.FormatAudioLabel(audioMode)
                : "";
            _baseRecordingTag = (format == RegionRecordFormat.Mp4 ? $"MP4 · {fps}fps" : $"GIF · {fps}fps") + audioSuffix;
            _recordingTag = PillLabel(_baseRecordingTag, NativeVisuals.Brush(148, 163, 184));
            _contentPanel.Children.Add(_recordingTag);

            _pauseButton = ActionPill("暂停 (F9)", "暂停或继续录制 (F9)", _onTogglePause);
            _contentPanel.Children.Add(_pauseButton);
            _contentPanel.Children.Add(PrimaryPill("■ 保存 (F10)", "停止录制并保存 (F10)", NativeVisuals.Brush(37, 99, 235), _onStopAndSave));
            _contentPanel.Children.Add(ActionPill("放弃", "放弃本次录制", _onDiscardOrCancel));
        }

        public void UpdateRecordingUi(bool paused, TimeSpan elapsed, string? audioNotice)
        {
            if (_recDot != null)
            {
                _recDot.Fill = paused ? NativeVisuals.Brush(245, 158, 11) : NativeVisuals.Brush(239, 68, 68);
            }
            if (_clockText != null)
            {
                _clockText.Text = RegionRecordPolicy.FormatDuration(elapsed);
            }
            if (_recordingTag != null)
            {
                _recordingTag.Text = paused
                    ? "已暂停"
                    : (!string.IsNullOrWhiteSpace(audioNotice) ? audioNotice : _baseRecordingTag);
            }
            if (_pauseButton != null)
            {
                var target = paused ? "继续 (F9)" : "暂停 (F9)";
                if (!Equals(_pauseButton.Content, target))
                {
                    _pauseButton.Content = target;
                }
            }
        }

        public void SetSavingState()
        {
            _inReadyState = false;
            _inCountdownState = false;
            _autoDismissTimer.Stop();
            _contentPanel.Children.Clear();
            _contentPanel.Children.Add(PillLabel("正在封装保存...", NativeVisuals.Brush(226, 232, 240)));
        }

        public void SetDoneState(string filePath, long fileBytes, TimeSpan duration, bool copiedToClipboard, string? audioNotice)
        {
            _inReadyState = false;
            _inCountdownState = false;
            _contentPanel.Children.Clear();

            var prefix = copiedToClipboard ? "已保存并复制" : "已保存";
            var summary = $"{prefix} · {RegionRecordPolicy.FormatFileSize(fileBytes)} ({RegionRecordPolicy.FormatDuration(duration)})";
            if (!string.IsNullOrWhiteSpace(audioNotice))
            {
                summary += " · " + audioNotice;
            }
            _statusText = PillLabel(summary, NativeVisuals.Brush(125, 211, 252));
            _contentPanel.Children.Add(_statusText);
            _contentPanel.Children.Add(ActionPill("播放", "使用系统默认程序打开", _onOpenFile));
            _contentPanel.Children.Add(ActionPill("打开目录", "在资源管理器中定位文件", _onOpenFolder));
            _contentPanel.Children.Add(ActionPill("另存为", "复制保存到其他位置", _onSaveAs));
            _contentPanel.Children.Add(ActionPill("×", "关闭", _onClose));

            _autoDismissTimer.Stop();
            _autoDismissTimer.Start();
        }

        public void ShowStatusHint(string text)
        {
            if (_statusText != null)
            {
                _statusText.Text = text;
            }
            _autoDismissTimer.Stop();
            _autoDismissTimer.Start();
        }

        public void ShowError(string message)
        {
            _inReadyState = false;
            _inCountdownState = false;
            UnregisterSessionHotKeys();
            _contentPanel.Children.Clear();
            _contentPanel.Children.Add(PillLabel(message, NativeVisuals.Brush(252, 165, 165)));
            _contentPanel.Children.Add(ActionPill("关闭", "关闭", _onClose));
            _autoDismissTimer.Stop();
            _autoDismissTimer.Start();
        }

        public void CloseFromSession()
        {
            _autoDismissTimer.Stop();
            UnregisterSessionHotKeys();
            if (_hwndSource != null)
            {
                _hwndSource.RemoveHook(WndProcHook);
                _hwndSource = null;
            }
            _allowClose = true;
            Close();
        }

        private void HandleKeyDown(object sender, KeyEventArgs e)
        {
            if (e.Key == Key.Escape)
            {
                e.Handled = true;
                if (_inCountdownState)
                {
                    _onCancelCountdown();
                }
                else
                {
                    _onDiscardOrCancel();
                }
                return;
            }
            if (_inReadyState && (e.Key == Key.Enter || e.Key == Key.Space))
            {
                e.Handled = true;
                _onStart();
            }
        }

        private void DockNearRegion()
        {
            UpdateLayout();
            var scale = NativeMethods.DpiScaleForPoint(_region.X + _region.Width / 2, _region.Y + _region.Height / 2);
            var scaleX = Math.Max(0.1, scale.ScaleX);
            var scaleY = Math.Max(0.1, scale.ScaleY);
            var barW = Math.Max(180, (int)Math.Round(ActualWidth * scaleX));
            var barH = Math.Max(48, (int)Math.Round(ActualHeight * scaleY));
            var gap = (int)Math.Round(12 * scaleY);

            var monitors = NativeMethods.MonitorBounds();
            var monitor = monitors.FirstOrDefault(m =>
                _region.X + _region.Width / 2 >= m.X && _region.X + _region.Width / 2 < m.X + m.Width &&
                _region.Y + _region.Height / 2 >= m.Y && _region.Y + _region.Height / 2 < m.Y + m.Height);
            if (monitor.Width <= 0 || monitor.Height <= 0)
            {
                monitor = monitors.Count > 0 ? monitors[0] : new Int32Rect(0, 0, 1920, 1080);
            }

            var x = _region.X + (_region.Width - barW) / 2;
            var y = _region.Bottom + gap;
            if (y + barH > monitor.Y + monitor.Height - 8)
            {
                y = _region.Y - barH - gap;
            }
            if (y < monitor.Y + 8)
            {
                y = monitor.Y + monitor.Height - barH - 16;
            }
            x = Math.Clamp(x, monitor.X + 8, Math.Max(monitor.X + 8, monitor.X + monitor.Width - barW - 8));

            Left = x / scaleX;
            Top = y / scaleY;
        }

        private static TextBlock PillLabel(string text, Brush foreground)
        {
            return new TextBlock
            {
                Text = text,
                Foreground = foreground,
                FontFamily = NativeVisuals.ToolbarFont,
                FontSize = 11.5,
                Margin = new Thickness(0, 0, 8, 0),
                VerticalAlignment = VerticalAlignment.Center
            };
        }

        private static WpfButton ActionPill(string text, string tooltip, Action onClick)
        {
            return BuildPillButton(text, tooltip, NativeVisuals.Brush(52, 148, 163, 184), NativeVisuals.Brush(241, 245, 249), onClick);
        }

        private static WpfButton PrimaryPill(string text, string tooltip, Brush background, Action onClick)
        {
            return BuildPillButton(text, tooltip, background, WpfBrushes.White, onClick);
        }

        private static WpfButton BuildPillButton(string text, string tooltip, Brush background, Brush foreground, Action onClick)
        {
            var btn = new WpfButton
            {
                Content = text,
                ToolTip = tooltip,
                Background = background,
                Foreground = foreground,
                FontFamily = NativeVisuals.ToolbarFont,
                FontSize = 11.5,
                FontWeight = FontWeights.Medium,
                Padding = new Thickness(9, 4, 9, 4),
                Margin = new Thickness(3, 0, 0, 0),
                BorderThickness = new Thickness(0),
                Cursor = Cursors.Hand,
                Focusable = false,
                Template = PillTemplate()
            };
            btn.Click += (_, _) => onClick();
            return btn;
        }

        private static ControlTemplate PillTemplate()
        {
            var template = new ControlTemplate(typeof(WpfButton));
            var border = new FrameworkElementFactory(typeof(Border));
            border.Name = "Chrome";
            border.SetValue(Border.CornerRadiusProperty, new CornerRadius(6));
            border.SetBinding(Border.BackgroundProperty, new System.Windows.Data.Binding(nameof(WpfButton.Background))
            {
                RelativeSource = new System.Windows.Data.RelativeSource(System.Windows.Data.RelativeSourceMode.TemplatedParent)
            });
            border.SetBinding(Border.PaddingProperty, new System.Windows.Data.Binding(nameof(WpfButton.Padding))
            {
                RelativeSource = new System.Windows.Data.RelativeSource(System.Windows.Data.RelativeSourceMode.TemplatedParent)
            });

            var presenter = new FrameworkElementFactory(typeof(ContentPresenter));
            presenter.SetValue(ContentPresenter.HorizontalAlignmentProperty, HorizontalAlignment.Center);
            presenter.SetValue(ContentPresenter.VerticalAlignmentProperty, VerticalAlignment.Center);
            border.AppendChild(presenter);
            template.VisualTree = border;

            var hover = new Trigger { Property = UIElement.IsMouseOverProperty, Value = true };
            hover.Setters.Add(new Setter(UIElement.OpacityProperty, 0.88, "Chrome"));
            template.Triggers.Add(hover);

            return template;
        }

        private static WpfButton? FindAncestorButton(DependencyObject current)
        {
            while (current != null)
            {
                if (current is WpfButton btn) return btn;
                current = VisualTreeHelper.GetParent(current);
            }
            return null;
        }
    }
}
