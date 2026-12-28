namespace Fancun.CaptureHost;

internal readonly record struct SnapRect(double X, double Y, double Width, double Height, string Title, bool IsDesktop)
{
    public double Left => X;
    public double Top => Y;
    public double Right => X + Width;
    public double Bottom => Y + Height;
    public bool IsEmpty => Width < 2 || Height < 2;

    public bool Contains(double px, double py)
    {
        return !IsEmpty && px >= Left && px <= Right && py >= Top && py <= Bottom;
    }
}

internal readonly record struct EdgeSnapResult(
    double Left,
    double Top,
    double Right,
    double Bottom,
    double? GuideX,
    double? GuideY);

internal sealed class WindowSnapResolver
{
    public const double DefaultSnapThresholdDip = 8.0;
    public const double ClickCommitMaxDragDip = 4.0;

    private readonly double _monitorWidth;
    private readonly double _monitorHeight;
    private readonly List<SnapRect> _windows;
    private readonly double[] _verticalEdges;
    private readonly double[] _horizontalEdges;

    public WindowSnapResolver(
        PixelRect monitorPhysicalBounds,
        double scaleX,
        double scaleY,
        IReadOnlyList<WindowCandidate>? candidates)
    {
        var safeScaleX = scaleX > 0 ? scaleX : 1.0;
        var safeScaleY = scaleY > 0 ? scaleY : 1.0;
        _monitorWidth = Math.Max(1, monitorPhysicalBounds.Width / safeScaleX);
        _monitorHeight = Math.Max(1, monitorPhysicalBounds.Height / safeScaleY);

        var windows = new List<SnapRect>();
        var vEdges = new SortedSet<double> { 0, _monitorWidth };
        var hEdges = new SortedSet<double> { 0, _monitorHeight };

        if (candidates != null)
        {
            foreach (var candidate in candidates)
            {
                var visible = candidate.VisibleBounds;
                if (visible.IsEmpty)
                {
                    continue;
                }
                var interLeft = Math.Max(monitorPhysicalBounds.X, visible.X);
                var interTop = Math.Max(monitorPhysicalBounds.Y, visible.Y);
                var interRight = Math.Min(monitorPhysicalBounds.Right, visible.Right);
                var interBottom = Math.Min(monitorPhysicalBounds.Bottom, visible.Bottom);
                var interW = interRight - interLeft;
                var interH = interBottom - interTop;
                if (interW < 16 || interH < 16)
                {
                    continue;
                }

                var dipX = (interLeft - monitorPhysicalBounds.X) / safeScaleX;
                var dipY = (interTop - monitorPhysicalBounds.Y) / safeScaleY;
                var dipW = interW / safeScaleX;
                var dipH = interH / safeScaleY;
                if (dipW < 12 || dipH < 12)
                {
                    continue;
                }

                var snap = new SnapRect(dipX, dipY, dipW, dipH, candidate.Title ?? "", IsDesktop: false);
                windows.Add(snap);
                vEdges.Add(Math.Round(snap.Left, 2));
                vEdges.Add(Math.Round(snap.Right, 2));
                hEdges.Add(Math.Round(snap.Top, 2));
                hEdges.Add(Math.Round(snap.Bottom, 2));
            }
        }

        // Fallback full-monitor candidate at the back of Z-order for empty desktop areas.
        windows.Add(new SnapRect(0, 0, _monitorWidth, _monitorHeight, "桌面", IsDesktop: true));

        _windows = windows;
        _verticalEdges = vEdges.ToArray();
        _horizontalEdges = hEdges.ToArray();
    }

    public int WindowCount => _windows.Count;

    /// <summary>
    /// Returns the topmost visible window (in Z-order) containing the monitor-local DIP point,
    /// or the full-monitor desktop rect if no app window is under the cursor.
    /// </summary>
    public SnapRect? ResolveHoverWindow(double dipX, double dipY, bool snapEnabled = true)
    {
        if (!snapEnabled || dipX < 0 || dipY < 0 || dipX > _monitorWidth || dipY > _monitorHeight)
        {
            return null;
        }
        foreach (var win in _windows)
        {
            if (win.Contains(dipX, dipY))
            {
                return win;
            }
        }
        return null;
    }

    /// <summary>
    /// Returns true if a pointer down+up gesture stayed within click tolerance and should commit the hovered window.
    /// </summary>
    public static bool ShouldCommitHoverClick(double startX, double startY, double endX, double endY)
    {
        return Math.Abs(endX - startX) < ClickCommitMaxDragDip && Math.Abs(endY - startY) < ClickCommitMaxDragDip;
    }

    /// <summary>
    /// Snaps the active corner point while dragging a new selection rectangle.
    /// </summary>
    public (double X, double Y, double? GuideX, double? GuideY) SnapPoint(
        double x,
        double y,
        bool snapEnabled = true,
        double threshold = DefaultSnapThresholdDip)
    {
        if (!snapEnabled || threshold <= 0)
        {
            return (Math.Clamp(x, 0, _monitorWidth), Math.Clamp(y, 0, _monitorHeight), null, null);
        }
        var (sx, gx) = SnapAxis(x, _verticalEdges, threshold);
        var (sy, gy) = SnapAxis(y, _horizontalEdges, threshold);
        return (Math.Clamp(sx, 0, _monitorWidth), Math.Clamp(sy, 0, _monitorHeight), gx, gy);
    }

    /// <summary>
    /// Magnetically snaps a moving selection's left/right and top/bottom edges to window/monitor borders
    /// while preserving exact width and height.
    /// </summary>
    public EdgeSnapResult SnapMove(
        double x,
        double y,
        double width,
        double height,
        bool snapEnabled = true,
        double threshold = DefaultSnapThresholdDip)
    {
        var maxX = Math.Max(0, _monitorWidth - width);
        var maxY = Math.Max(0, _monitorHeight - height);
        x = Math.Clamp(x, 0, maxX);
        y = Math.Clamp(y, 0, maxY);
        if (!snapEnabled || threshold <= 0)
        {
            return new EdgeSnapResult(x, y, x + width, y + height, null, null);
        }

        double? guideX = null;
        var (snapLeft, leftGuide) = SnapAxis(x, _verticalEdges, threshold);
        var (snapRight, rightGuide) = SnapAxis(x + width, _verticalEdges, threshold);
        var leftDelta = leftGuide.HasValue ? Math.Abs(snapLeft - x) : double.PositiveInfinity;
        var rightDelta = rightGuide.HasValue ? Math.Abs(snapRight - (x + width)) : double.PositiveInfinity;
        if (leftDelta <= rightDelta && leftGuide.HasValue)
        {
            x = Math.Clamp(snapLeft, 0, maxX);
            guideX = leftGuide;
        }
        else if (rightGuide.HasValue)
        {
            x = Math.Clamp(snapRight - width, 0, maxX);
            guideX = rightGuide;
        }

        double? guideY = null;
        var (snapTop, topGuide) = SnapAxis(y, _horizontalEdges, threshold);
        var (snapBottom, bottomGuide) = SnapAxis(y + height, _horizontalEdges, threshold);
        var topDelta = topGuide.HasValue ? Math.Abs(snapTop - y) : double.PositiveInfinity;
        var bottomDelta = bottomGuide.HasValue ? Math.Abs(snapBottom - (y + height)) : double.PositiveInfinity;
        if (topDelta <= bottomDelta && topGuide.HasValue)
        {
            y = Math.Clamp(snapTop, 0, maxY);
            guideY = topGuide;
        }
        else if (bottomGuide.HasValue)
        {
            y = Math.Clamp(snapBottom - height, 0, maxY);
            guideY = bottomGuide;
        }

        return new EdgeSnapResult(x, y, x + width, y + height, guideX, guideY);
    }

    /// <summary>
    /// Magnetically snaps whichever edges are being resized by the active anchor.
    /// </summary>
    public EdgeSnapResult SnapResize(
        double left,
        double top,
        double right,
        double bottom,
        bool snapLeft,
        bool snapTop,
        bool snapRight,
        bool snapBottom,
        bool snapEnabled = true,
        double threshold = DefaultSnapThresholdDip)
    {
        if (!snapEnabled || threshold <= 0)
        {
            return new EdgeSnapResult(left, top, right, bottom, null, null);
        }
        double? guideX = null;
        double? guideY = null;
        if (snapLeft)
        {
            (left, guideX) = SnapAxis(left, _verticalEdges, threshold);
        }
        else if (snapRight)
        {
            (right, guideX) = SnapAxis(right, _verticalEdges, threshold);
        }
        if (snapTop)
        {
            (top, guideY) = SnapAxis(top, _horizontalEdges, threshold);
        }
        else if (snapBottom)
        {
            (bottom, guideY) = SnapAxis(bottom, _horizontalEdges, threshold);
        }
        return new EdgeSnapResult(left, top, right, bottom, guideX, guideY);
    }

    private static (double Value, double? Guide) SnapAxis(double value, double[] edges, double threshold)
    {
        var bestDist = threshold + 0.0001;
        double bestEdge = value;
        bool snapped = false;
        foreach (var edge in edges)
        {
            var dist = Math.Abs(edge - value);
            if (dist < bestDist)
            {
                bestDist = dist;
                bestEdge = edge;
                snapped = true;
            }
        }
        return snapped ? (bestEdge, bestEdge) : (value, null);
    }
}
