namespace Fancun.CaptureHost;

internal static class WindowSnapTests
{
    public static void Run()
    {
        TestHoverPrefersTopmostWindowInZOrderAndClipsToMonitor();
        TestHoverFallsBackToDesktopAndRespectsAltDisable();
        TestPointMoveAndResizeMagneticSnapping();
        TestClickCommitTolerance();
    }

    private static void TestHoverPrefersTopmostWindowInZOrderAndClipsToMonitor()
    {
        var monitor = new PixelRect(0, 0, 1920, 1080);
        var candidates = new List<WindowCandidate>
        {
            // Front window (topmost)
            new(1, 100, "VS Code", "Chrome_WidgetWin_1", new PixelRect(200, 100, 800, 600), new PixelRect(193, 100, 814, 607)),
            // Back window overlapping front window and extending beyond right edge
            new(2, 101, "Browser", "Chrome_WidgetWin_1", new PixelRect(100, 50, 2000, 900), new PixelRect(100, 50, 2000, 900))
        };
        var resolver = new WindowSnapResolver(monitor, scaleX: 1.0, scaleY: 1.0, candidates);

        var insideFront = resolver.ResolveHoverWindow(500, 300);
        Assert(insideFront.HasValue && insideFront.Value.Title == "VS Code", "topmost window should win overlap");
        Assert(Math.Abs(insideFront!.Value.Width - 800) < 0.1, "front window width should match visible bounds");

        var onlyBack = resolver.ResolveHoverWindow(1200, 300);
        Assert(onlyBack.HasValue && onlyBack.Value.Title == "Browser", "non-overlapped region should hit back window");
        Assert(Math.Abs(onlyBack!.Value.Right - 1920) < 0.1, "window extending past monitor edge must clamp to monitor");
    }

    private static void TestHoverFallsBackToDesktopAndRespectsAltDisable()
    {
        var monitor = new PixelRect(0, 0, 2560, 1440);
        var candidates = new List<WindowCandidate>
        {
            new(1, 100, "Small App", "App", new PixelRect(100, 100, 400, 300), new PixelRect(100, 100, 400, 300))
        };
        var resolver = new WindowSnapResolver(monitor, scaleX: 2.0, scaleY: 2.0, candidates);

        // On 200% DPI monitor, dip size is 1280 x 720, Small App is (50, 50, 200, 150)
        var app = resolver.ResolveHoverWindow(100, 100);
        Assert(app.HasValue && !app.Value.IsDesktop && Math.Abs(app.Value.Width - 200) < 0.1, "DPI-scaled window rect mismatch");

        var desktop = resolver.ResolveHoverWindow(900, 500);
        Assert(desktop.HasValue && desktop.Value.IsDesktop && Math.Abs(desktop.Value.Width - 1280) < 0.1, "empty area should snap to desktop monitor");

        var disabled = resolver.ResolveHoverWindow(100, 100, snapEnabled: false);
        Assert(!disabled.HasValue, "Alt-disabled snapping should return null");
    }

    private static void TestPointMoveAndResizeMagneticSnapping()
    {
        var monitor = new PixelRect(0, 0, 1920, 1080);
        var candidates = new List<WindowCandidate>
        {
            new(1, 100, "Panel", "App", new PixelRect(300, 200, 500, 400), new PixelRect(300, 200, 500, 400))
        };
        var resolver = new WindowSnapResolver(monitor, 1.0, 1.0, candidates);

        // SnapPoint within 8px of (300, 200)
        var pt = resolver.SnapPoint(305, 195);
        Assert(Math.Abs(pt.X - 300) < 0.01 && Math.Abs(pt.Y - 200) < 0.01, "point should snap to nearby window corner");
        Assert(pt.GuideX == 300 && pt.GuideY == 200, "snap guides should report snapped coordinates");

        // SnapMove right edge near 800 while preserving width=100
        var mv = resolver.SnapMove(696, 204, 100, 80);
        Assert(Math.Abs(mv.Right - 800) < 0.01 && Math.Abs(mv.Left - 700) < 0.01, "moving selection right edge should snap to 800");
        Assert(Math.Abs(mv.Top - 200) < 0.01 && Math.Abs(mv.Bottom - 280) < 0.01, "moving selection top edge should snap to 200");

        // SnapResize bottom-right near (800, 600)
        var rs = resolver.SnapResize(300, 200, 795, 605, snapLeft: false, snapTop: false, snapRight: true, snapBottom: true);
        Assert(Math.Abs(rs.Right - 800) < 0.01 && Math.Abs(rs.Bottom - 600) < 0.01, "resize should snap active edges");

        // Bypass when Alt held (snapEnabled=false)
        var free = resolver.SnapPoint(305, 195, snapEnabled: false);
        Assert(Math.Abs(free.X - 305) < 0.01 && !free.GuideX.HasValue, "disabled snapping must leave point untouched");
    }

    private static void TestClickCommitTolerance()
    {
        Assert(WindowSnapResolver.ShouldCommitHoverClick(100, 100, 102, 101), "tiny jitter should commit hovered window");
        Assert(!WindowSnapResolver.ShouldCommitHoverClick(100, 100, 110, 100), "drag should start custom selection");
    }

    private static void Assert(bool condition, string message)
    {
        if (!condition)
        {
            throw new InvalidOperationException("WindowSnapTests failed: " + message);
        }
    }
}
