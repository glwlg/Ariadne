namespace Fancun.CaptureHost;

internal static class LivePinTests
{
    public static void Run()
    {
        TestWindowTargetResolution();
        TestDpiCropScaling();
        TestKeepAliveEdgeAnchorAndRecoveryStore();
        TestLivePinGeometry();
    }

    private static void TestWindowTargetResolution()
    {
        var candidates = new List<WindowCandidate>
        {
            // Shell desktop/taskbar must be ignored even if first.
            new(10, 100, "Program Manager", "Progman", new PixelRect(0, 0, 1920, 1080), new PixelRect(0, 0, 1920, 1080)),
            // Topmost app window (e.g., Windows Terminal) with invisible 7px shadow frame.
            new(20, 200, "Windows Terminal", "CASCADIA_HOSTING_WINDOW_CLASS",
                new PixelRect(200, 100, 900, 600),
                new PixelRect(193, 100, 914, 607)),
            // Background app window (e.g., VS Code) covering whole screen.
            new(30, 300, "VS Code", "Chrome_WidgetWin_1",
                new PixelRect(0, 0, 1920, 1040),
                new PixelRect(-7, 0, 1934, 1047)),
        };

        // Selection inside Terminal should pick Terminal (highest Z-order) and compute crop relative to WindowBounds.
        var match = WindowTargetResolver.Resolve(candidates, new PixelRect(250, 150, 400, 250));
        if (match == null) throw new InvalidOperationException("expected Terminal window match");
        AssertEqual(20L, match.Window.Handle, "topmost window under selection center wins");
        AssertEqual(new PixelRect(57, 50, 400, 250), match.SourceCrop, "crop is offset from GetWindowRect origin");

        // Selection outside Terminal should pick VS Code underneath.
        var codeMatch = WindowTargetResolver.Resolve(candidates, new PixelRect(1200, 200, 500, 300));
        if (codeMatch == null) throw new InvalidOperationException("expected VS Code match");
        AssertEqual(30L, codeMatch.Window.Handle, "background window wins when topmost does not intersect");
        AssertEqual(new PixelRect(1207, 200, 500, 300), codeMatch.SourceCrop, "background window crop accounts for shadow offset");

        // Empty candidates or shell-only returns null.
        var none = WindowTargetResolver.Resolve([candidates[0]], new PixelRect(100, 100, 200, 200));
        if (none != null) throw new InvalidOperationException("ignored shell window must not match");
    }

    private static void TestDpiCropScaling()
    {
        var crop = new PixelRect(100, 80, 400, 200);
        // DPI-virtualized window: GetWindowRect is 1000x800, DwmQueryThumbnailSourceSize reports 1500x1200 (1.5x).
        var scaled = WindowTargetResolver.ScaleCropToThumbnailSource(crop, 1000, 800, 1500, 1200);
        AssertEqual(new PixelRect(150, 120, 600, 300), scaled, "crop scales proportionally to DWM thumbnail source size");

        // Shrunk target window clamps cleanly inside valid thumbnail dimensions.
        var clamped = WindowTargetResolver.ScaleCropToThumbnailSource(new PixelRect(900, 700, 400, 300), 1000, 800, 500, 400);
        AssertEqual(true, clamped.X >= 0 && clamped.Right <= 500 && clamped.Y >= 0 && clamped.Bottom <= 400, "clamped crop stays within thumbnail bounds");
    }

    private static void TestKeepAliveEdgeAnchorAndRecoveryStore()
    {
        var monitors = new List<PixelRect>
        {
            new(0, 0, 1920, 1080),
            new(1920, 0, 2560, 1440)
        };
        var (x, y) = LivePinKeepAlivePlanner.ComputeEdgeAnchorPosition(new PixelRect(300, 200, 900, 600), monitors, 2);
        AssertEqual(4478, x, "2px edge anchor sits 2px inside virtual desktop right edge");
        AssertEqual(200, y, "edge anchor preserves Y inside virtual desktop");

        var root = Path.Combine(Path.GetTempPath(), "fancun-livepin-tests-" + Guid.NewGuid().ToString("N"));
        var recoveryPath = Path.Combine(root, "live_pin_recovery.json");
        try
        {
            var record = new LivePinRecoveryRecord
            {
                Handle = 123456,
                ProcessId = 7890,
                OriginalX = 120,
                OriginalY = 80,
                OriginalWidth = 900,
                OriginalHeight = 600,
                OriginalExStyle = 0x00040100,
                StowedAtUnixMs = 1797500000000
            };
            LivePinRecoveryStore.Save([record], recoveryPath);
            var loaded = LivePinRecoveryStore.Load(recoveryPath);
            AssertEqual(1, loaded.Count, "recovery store reloads persisted stowed window");
            AssertEqual(123456L, loaded[0].Handle, "recovery handle round-trips");
            AssertEqual(7890u, loaded[0].ProcessId, "recovery PID round-trips");
            AssertEqual(0x00040100L, loaded[0].OriginalExStyle, "recovery exStyle round-trips");

            LivePinRecoveryStore.Save([], recoveryPath);
            AssertEqual(false, File.Exists(recoveryPath), "empty recovery store deletes recovery file");
        }
        finally
        {
            if (Directory.Exists(root))
            {
                Directory.Delete(root, true);
            }
        }
    }

    private static void TestLivePinGeometry()
    {
        AssertEqual(0.85, LivePinGeometry.NextOpacity(1.0), "opacity cycles 100% -> 85%");
        AssertEqual(0.65, LivePinGeometry.NextOpacity(0.85), "opacity cycles 85% -> 65%");
        AssertEqual(0.45, LivePinGeometry.NextOpacity(0.65), "opacity cycles 65% -> 45%");
        AssertEqual(1.0, LivePinGeometry.NextOpacity(0.45), "opacity cycles 45% -> 100%");

        var (w, h) = LivePinGeometry.ComputeZoomedSize(400, 200, 1.5);
        AssertEqual(600, w, "zoom preserves aspect width");
        AssertEqual(300, h, "zoom preserves aspect height");
    }

    private static void AssertEqual<T>(T expected, T actual, string behavior)
    {
        if (!EqualityComparer<T>.Default.Equals(expected, actual))
        {
            throw new InvalidOperationException($"{behavior}: expected {expected}, got {actual}");
        }
    }
}
