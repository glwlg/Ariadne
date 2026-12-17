using System.IO;
using System.Text.Json;

namespace Fancun.CaptureHost;

internal readonly record struct PixelRect(int X, int Y, int Width, int Height)
{
    public int Right => X + Math.Max(0, Width);
    public int Bottom => Y + Math.Max(0, Height);
    public bool IsEmpty => Width <= 0 || Height <= 0;

    public bool ContainsPoint(int px, int py)
    {
        return !IsEmpty && px >= X && px < Right && py >= Y && py < Bottom;
    }

    public long IntersectionArea(PixelRect other)
    {
        if (IsEmpty || other.IsEmpty)
        {
            return 0;
        }
        var left = Math.Max(X, other.X);
        var top = Math.Max(Y, other.Y);
        var right = Math.Min(Right, other.Right);
        var bottom = Math.Min(Bottom, other.Bottom);
        if (right <= left || bottom <= top)
        {
            return 0;
        }
        return (long)(right - left) * (bottom - top);
    }

    public PixelRect Intersect(PixelRect other)
    {
        if (IsEmpty || other.IsEmpty)
        {
            return new PixelRect(0, 0, 0, 0);
        }
        var left = Math.Max(X, other.X);
        var top = Math.Max(Y, other.Y);
        var right = Math.Min(Right, other.Right);
        var bottom = Math.Min(Bottom, other.Bottom);
        if (right <= left || bottom <= top)
        {
            return new PixelRect(0, 0, 0, 0);
        }
        return new PixelRect(left, top, right - left, bottom - top);
    }
}

internal sealed record WindowCandidate(
    long Handle,
    uint ProcessId,
    string Title,
    string ClassName,
    PixelRect VisibleBounds,
    PixelRect WindowBounds);

internal sealed record LivePinTargetMatch(
    WindowCandidate Window,
    PixelRect SourceCrop);

internal static class WindowTargetResolver
{
    private static readonly HashSet<string> IgnoredClasses = new(StringComparer.OrdinalIgnoreCase)
    {
        "Progman",
        "WorkerW",
        "Shell_TrayWnd",
        "Shell_SecondaryTrayWnd",
        "Windows.UI.Core.CoreWindow",
        "ApplicationManager_ImmersiveShellWindow",
        "EdgeUiInputTopWndClass",
        "MultitaskingViewFrame",
        "ForegroundStaging"
    };

    public static bool IsIgnoredClass(string? className)
    {
        return !string.IsNullOrWhiteSpace(className) && IgnoredClasses.Contains(className.Trim());
    }

    /// <summary>
    /// Resolves the best visible window behind a screen selection rectangle.
    /// Candidates must be supplied in topmost-to-bottommost Z-order (as returned by EnumWindows).
    /// </summary>
    public static LivePinTargetMatch? Resolve(IReadOnlyList<WindowCandidate> candidates, PixelRect selection)
    {
        if (candidates.Count == 0 || selection.Width < 2 || selection.Height < 2)
        {
            return null;
        }

        var centerX = selection.X + selection.Width / 2;
        var centerY = selection.Y + selection.Height / 2;
        var selectionArea = Math.Max(1L, (long)selection.Width * selection.Height);

        WindowCandidate? centerMatch = null;
        WindowCandidate? bestOverlap = null;
        long bestOverlapArea = 0;

        foreach (var candidate in candidates)
        {
            if (candidate.Handle == 0 || candidate.VisibleBounds.IsEmpty || candidate.WindowBounds.IsEmpty)
            {
                continue;
            }
            if (IsIgnoredClass(candidate.ClassName))
            {
                continue;
            }

            var overlap = candidate.VisibleBounds.IntersectionArea(selection);
            if (overlap <= 0)
            {
                continue;
            }

            if (centerMatch == null && candidate.VisibleBounds.ContainsPoint(centerX, centerY))
            {
                // Prefer the topmost window under the selection center when it covers at least 20% of the selection.
                if (overlap * 5 >= selectionArea)
                {
                    centerMatch = candidate;
                }
            }

            if (overlap > bestOverlapArea)
            {
                bestOverlapArea = overlap;
                bestOverlap = candidate;
            }
        }

        var winner = centerMatch ?? bestOverlap;
        if (winner == null)
        {
            return null;
        }

        var crop = ComputeSourceCrop(winner.WindowBounds, selection);
        if (crop.Width < 2 || crop.Height < 2)
        {
            return null;
        }

        return new LivePinTargetMatch(winner, crop);
    }

    public static PixelRect ComputeSourceCrop(PixelRect windowBounds, PixelRect selection)
    {
        var intersected = windowBounds.Intersect(selection);
        if (intersected.IsEmpty)
        {
            return new PixelRect(0, 0, 0, 0);
        }
        return new PixelRect(
            intersected.X - windowBounds.X,
            intersected.Y - windowBounds.Y,
            intersected.Width,
            intersected.Height);
    }

    /// <summary>
    /// Maps a source crop computed in GetWindowRect pixel coordinates into DwmQueryThumbnailSourceSize
    /// coordinates (handles DPI-virtualized windows cleanly and clamps to valid bounds).
    /// </summary>
    public static PixelRect ScaleCropToThumbnailSource(
        PixelRect cropInWindowRect,
        int windowRectWidth,
        int windowRectHeight,
        int thumbSourceWidth,
        int thumbSourceHeight)
    {
        if (thumbSourceWidth <= 0 || thumbSourceHeight <= 0)
        {
            return new PixelRect(0, 0, 0, 0);
        }

        var srcW = Math.Max(1, windowRectWidth);
        var srcH = Math.Max(1, windowRectHeight);
        var scaleX = thumbSourceWidth / (double)srcW;
        var scaleY = thumbSourceHeight / (double)srcH;

        var left = Math.Clamp((int)Math.Round(cropInWindowRect.X * scaleX), 0, Math.Max(0, thumbSourceWidth - 1));
        var top = Math.Clamp((int)Math.Round(cropInWindowRect.Y * scaleY), 0, Math.Max(0, thumbSourceHeight - 1));
        var right = Math.Clamp((int)Math.Round(cropInWindowRect.Right * scaleX), left + 1, thumbSourceWidth);
        var bottom = Math.Clamp((int)Math.Round(cropInWindowRect.Bottom * scaleY), top + 1, thumbSourceHeight);

        return new PixelRect(left, top, Math.Max(1, right - left), Math.Max(1, bottom - top));
    }
}

internal static class LivePinGeometry
{
    public const double MinZoom = 0.25;
    public const double MaxZoom = 3.0;
    public const int MinDimensionPx = 64;
    public static readonly double[] OpacityPresets = [1.0, 0.85, 0.65, 0.45];

    public static double NextOpacity(double current)
    {
        for (var i = 0; i < OpacityPresets.Length; i++)
        {
            if (Math.Abs(current - OpacityPresets[i]) < 0.04)
            {
                return OpacityPresets[(i + 1) % OpacityPresets.Length];
            }
        }
        return OpacityPresets[1];
    }

    public static double ClampOpacity(double value)
    {
        return Math.Clamp(value, 0.25, 1.0);
    }

    public static (int Width, int Height) ComputeZoomedSize(int baseWidth, int baseHeight, double zoom)
    {
        var clampedZoom = Math.Clamp(zoom, MinZoom, MaxZoom);
        var width = Math.Max(MinDimensionPx, (int)Math.Round(Math.Max(1, baseWidth) * clampedZoom));
        var height = Math.Max(MinDimensionPx, (int)Math.Round(Math.Max(1, baseHeight) * clampedZoom));
        return (width, height);
    }
}

internal sealed class LivePinRecoveryRecord
{
    public long Handle { get; set; }
    public uint ProcessId { get; set; }
    public int OriginalX { get; set; }
    public int OriginalY { get; set; }
    public int OriginalWidth { get; set; }
    public int OriginalHeight { get; set; }
    public long OriginalExStyle { get; set; }
    public bool WasMinimized { get; set; }
    public bool WasMaximized { get; set; }
    public long StowedAtUnixMs { get; set; }
}

internal static class LivePinKeepAlivePlanner
{
    public const int DefaultVisibleEdgePx = 2;

    /// <summary>
    /// Computes an off-screen 2px edge-anchored position that preserves the window's exact width/height
    /// so DWM and Chromium/Electron compositors keep rendering at full frame rate without minimizing.
    /// </summary>
    public static (int X, int Y) ComputeEdgeAnchorPosition(
        PixelRect windowRect,
        IReadOnlyList<PixelRect> monitors,
        int visibleEdgePx = DefaultVisibleEdgePx)
    {
        var edge = Math.Clamp(visibleEdgePx, 1, 8);
        if (monitors.Count == 0)
        {
            return (1920 - edge, Math.Max(0, windowRect.Y));
        }

        var virtualLeft = int.MaxValue;
        var virtualTop = int.MaxValue;
        var virtualRight = int.MinValue;
        var virtualBottom = int.MinValue;
        foreach (var monitor in monitors)
        {
            if (monitor.IsEmpty) continue;
            virtualLeft = Math.Min(virtualLeft, monitor.X);
            virtualTop = Math.Min(virtualTop, monitor.Y);
            virtualRight = Math.Max(virtualRight, monitor.Right);
            virtualBottom = Math.Max(virtualBottom, monitor.Bottom);
        }

        if (virtualRight <= virtualLeft || virtualBottom <= virtualTop)
        {
            return (1920 - edge, Math.Max(0, windowRect.Y));
        }

        // Anchor 2px inside the rightmost virtual monitor edge; keep Y inside the virtual desktop.
        var anchorX = virtualRight - edge;
        var maxY = Math.Max(virtualTop, virtualBottom - Math.Min(windowRect.Height, 64));
        var anchorY = Math.Clamp(windowRect.Y, virtualTop, maxY);
        return (anchorX, anchorY);
    }
}

internal static class LivePinRecoveryStore
{
    private static readonly JsonSerializerOptions JsonOptions = new(JsonSerializerDefaults.Web)
    {
        WriteIndented = true
    };

    public static string DefaultPath()
    {
        var localAppData = Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData);
        if (string.IsNullOrWhiteSpace(localAppData))
        {
            localAppData = Path.GetTempPath();
        }
        return Path.Combine(localAppData, "Fancun", "live_pin_recovery.json");
    }

    public static List<LivePinRecoveryRecord> Load(string? path = null)
    {
        var target = string.IsNullOrWhiteSpace(path) ? DefaultPath() : path;
        try
        {
            if (!File.Exists(target))
            {
                return [];
            }
            var raw = File.ReadAllText(target);
            if (string.IsNullOrWhiteSpace(raw))
            {
                return [];
            }
            return JsonSerializer.Deserialize<List<LivePinRecoveryRecord>>(raw, JsonOptions) ?? [];
        }
        catch
        {
            return [];
        }
    }

    public static void Save(IReadOnlyCollection<LivePinRecoveryRecord> records, string? path = null)
    {
        var target = string.IsNullOrWhiteSpace(path) ? DefaultPath() : path;
        try
        {
            if (records.Count == 0)
            {
                if (File.Exists(target))
                {
                    File.Delete(target);
                }
                return;
            }
            var directory = Path.GetDirectoryName(target);
            if (!string.IsNullOrWhiteSpace(directory))
            {
                Directory.CreateDirectory(directory);
            }
            var temp = target + ".tmp";
            File.WriteAllText(temp, JsonSerializer.Serialize(records, JsonOptions));
            File.Move(temp, target, overwrite: true);
        }
        catch
        {
            // Recovery persistence is best-effort and must not block UI actions.
        }
    }
}
