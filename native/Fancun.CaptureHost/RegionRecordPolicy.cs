using System.Globalization;
using System.IO;
using System.Runtime.InteropServices;

namespace Fancun.CaptureHost;

internal enum RegionRecordFormat
{
    Mp4,
    Gif
}

internal enum RegionRecordAudioMode
{
    None,
    System,
    Microphone,
    SystemAndMicrophone
}

internal enum RegionRecordCursorMode
{
    CursorAndRipple,
    CursorOnly,
    Hidden
}

internal static class RegionRecordPolicy
{
    public const int MinRecordDimension = 16;
    public const int DefaultMp4Fps = 30;
    public const int DefaultGifFps = 12;

    /// <summary>
    /// Aligns width and height to even pixel counts (>= 16) required by H.264 YUV420 encoders
    /// while staying within monitor/virtual desktop bounds when provided.
    /// </summary>
    public static PixelRect NormalizeEvenRect(PixelRect selection, IReadOnlyList<PixelRect>? monitors = null)
    {
        var x = selection.X;
        var y = selection.Y;
        var w = Math.Max(MinRecordDimension, selection.Width);
        var h = Math.Max(MinRecordDimension, selection.Height);

        if ((w & 1) != 0) w++;
        if ((h & 1) != 0) h++;

        if (monitors != null && monitors.Count > 0)
        {
            var minX = int.MaxValue;
            var minY = int.MaxValue;
            var maxX = int.MinValue;
            var maxY = int.MinValue;
            foreach (var m in monitors)
            {
                if (m.IsEmpty) continue;
                minX = Math.Min(minX, m.X);
                minY = Math.Min(minY, m.Y);
                maxX = Math.Max(maxX, m.Right);
                maxY = Math.Max(maxY, m.Bottom);
            }
            if (maxX > minX && maxY > minY)
            {
                var maxW = Math.Max(MinRecordDimension, (maxX - minX) & ~1);
                var maxH = Math.Max(MinRecordDimension, (maxY - minY) & ~1);
                w = Math.Min(w, maxW);
                h = Math.Min(h, maxH);
                if (x + w > maxX) x = maxX - w;
                if (y + h > maxY) y = maxY - h;
                if (x < minX) x = minX;
                if (y < minY) y = minY;
            }
        }

        return new PixelRect(x, y, w, h);
    }

    public static uint EstimateMp4Bitrate(int width, int height, int fps)
    {
        var pixelsPerSec = (double)Math.Max(16, width) * Math.Max(16, height) * Math.Clamp(fps, 1, 60);
        // ~0.18 bits per pixel gives crisp UI text & smooth desktop motion at compact MP4 sizes.
        var target = (long)Math.Round(pixelsPerSec * 0.18);
        return (uint)Math.Clamp(target, 1_500_000L, 12_000_000L);
    }

    public static RegionRecordAudioMode NextAudioMode(RegionRecordAudioMode mode) => mode switch
    {
        RegionRecordAudioMode.None => RegionRecordAudioMode.System,
        RegionRecordAudioMode.System => RegionRecordAudioMode.Microphone,
        RegionRecordAudioMode.Microphone => RegionRecordAudioMode.SystemAndMicrophone,
        _ => RegionRecordAudioMode.None
    };

    public static string FormatAudioLabel(RegionRecordAudioMode mode) => mode switch
    {
        RegionRecordAudioMode.System => "系统声",
        RegionRecordAudioMode.Microphone => "麦克风",
        RegionRecordAudioMode.SystemAndMicrophone => "系统+麦",
        _ => "静音"
    };

    public static RegionRecordCursorMode NextCursorMode(RegionRecordCursorMode mode) => mode switch
    {
        RegionRecordCursorMode.CursorAndRipple => RegionRecordCursorMode.CursorOnly,
        RegionRecordCursorMode.CursorOnly => RegionRecordCursorMode.Hidden,
        _ => RegionRecordCursorMode.CursorAndRipple
    };

    public static string FormatCursorLabel(RegionRecordCursorMode mode) => mode switch
    {
        RegionRecordCursorMode.CursorAndRipple => "光标+波纹",
        RegionRecordCursorMode.CursorOnly => "仅光标",
        _ => "无光标"
    };

    public static string ResolveSaveDirectory(string? preferredDir)
    {
        var dir = preferredDir?.Trim() ?? "";
        if (!string.IsNullOrWhiteSpace(dir))
        {
            return dir;
        }
        var videos = Environment.GetFolderPath(Environment.SpecialFolder.MyVideos);
        if (!string.IsNullOrWhiteSpace(videos))
        {
            return Path.Combine(videos, "Fancun");
        }
        var pictures = Environment.GetFolderPath(Environment.SpecialFolder.MyPictures);
        if (!string.IsNullOrWhiteSpace(pictures))
        {
            return Path.Combine(pictures, "Fancun");
        }
        return Path.Combine(Path.GetTempPath(), "Fancun");
    }

    public static string BuildOutputPath(string? preferredDir, RegionRecordFormat format, DateTime? now = null)
    {
        var dir = ResolveSaveDirectory(preferredDir);
        var stamp = (now ?? DateTime.Now).ToString("yyyyMMdd_HHmmss", CultureInfo.InvariantCulture);
        var ext = format == RegionRecordFormat.Gif ? ".gif" : ".mp4";
        return Path.Combine(dir, "Fancun_Rec_" + stamp + ext);
    }

    public static string FormatDuration(TimeSpan elapsed)
    {
        if (elapsed < TimeSpan.Zero) elapsed = TimeSpan.Zero;
        var totalMinutes = (int)elapsed.TotalMinutes;
        return string.Create(CultureInfo.InvariantCulture, $"{totalMinutes:00}:{elapsed.Seconds:00}");
    }

    public static string FormatFileSize(long bytes)
    {
        if (bytes < 1024) return bytes + " B";
        if (bytes < 1024 * 1024) return (bytes / 1024.0).ToString("0.0", CultureInfo.InvariantCulture) + " KB";
        return (bytes / (1024.0 * 1024.0)).ToString("0.00", CultureInfo.InvariantCulture) + " MB";
    }
}

/// <summary>
/// Pure saturated 16-bit PCM mixer for combining WASAPI loopback and microphone streams.
/// </summary>
internal static class AudioMixer
{
    public static int MixPcm16Stereo(ReadOnlySpan<byte> streamA, ReadOnlySpan<byte> streamB, Span<byte> destination)
    {
        var byteLen = Math.Min(destination.Length, Math.Max(streamA.Length, streamB.Length)) & ~1;
        var sampleCount = byteLen / 2;
        var samplesA = MemoryMarshal.Cast<byte, short>(streamA[..(streamA.Length & ~1)]);
        var samplesB = MemoryMarshal.Cast<byte, short>(streamB[..(streamB.Length & ~1)]);
        var destSamples = MemoryMarshal.Cast<byte, short>(destination[..byteLen]);

        for (var i = 0; i < sampleCount; i++)
        {
            int a = i < samplesA.Length ? samplesA[i] : 0;
            int b = i < samplesB.Length ? samplesB[i] : 0;
            var sum = a + b;
            if (sum > short.MaxValue) sum = short.MaxValue;
            else if (sum < short.MinValue) sum = short.MinValue;
            destSamples[i] = (short)sum;
        }

        return byteLen;
    }
}

/// <summary>
/// Computes the tightest changed pixel bounding box between two top-down BGRA32 frames (comparing RGB only).
/// </summary>
internal static class GifDirtyRect
{
    public static PixelRect Compute(ReadOnlySpan<byte> prevBgra, ReadOnlySpan<byte> currBgra, int width, int height)
    {
        var expected = width * height * 4;
        if (width <= 0 || height <= 0 || prevBgra.Length < expected || currBgra.Length < expected)
        {
            return new PixelRect(0, 0, Math.Max(0, width), Math.Max(0, height));
        }

        var prevU32 = MemoryMarshal.Cast<byte, uint>(prevBgra[..expected]);
        var currU32 = MemoryMarshal.Cast<byte, uint>(currBgra[..expected]);

        var minX = width;
        var minY = height;
        var maxX = -1;
        var maxY = -1;

        for (var y = 0; y < height; y++)
        {
            var rowOff = y * width;
            var rowFirst = -1;
            for (var x = 0; x < width; x++)
            {
                if (((prevU32[rowOff + x] ^ currU32[rowOff + x]) & 0x00FFFFFFu) != 0)
                {
                    rowFirst = x;
                    break;
                }
            }
            if (rowFirst < 0) continue;

            var rowLast = rowFirst;
            for (var x = width - 1; x > rowFirst; x--)
            {
                if (((prevU32[rowOff + x] ^ currU32[rowOff + x]) & 0x00FFFFFFu) != 0)
                {
                    rowLast = x;
                    break;
                }
            }

            if (y < minY) minY = y;
            if (y > maxY) maxY = y;
            if (rowFirst < minX) minX = rowFirst;
            if (rowLast > maxX) maxX = rowLast;
        }

        if (maxX < minX || maxY < minY)
        {
            return new PixelRect(0, 0, 0, 0);
        }
        return new PixelRect(minX, minY, maxX - minX + 1, maxY - minY + 1);
    }
}

/// <summary>
/// Renders anti-aliased expanding click ripple rings directly onto a top-down BGRA32 frame buffer.
/// </summary>
internal static class ClickRippleRenderer
{
    public static void DrawRingBgra(byte[] bgra, int width, int height, int cx, int cy, double progress01, bool isRightClick)
    {
        if (width <= 0 || height <= 0 || bgra.Length < width * height * 4) return;
        if (progress01 < 0.0 || progress01 >= 1.0) return;

        var eased = 1.0 - Math.Pow(1.0 - progress01, 2.2);
        var radius = 6.0 + eased * 22.0;
        var baseAlpha = 0.88 * Math.Pow(1.0 - progress01, 1.35);
        if (baseAlpha <= 0.01) return;

        const double ringHalfWidth = 2.1;
        const double feather = 1.25;
        var outerLimit = radius + ringHalfWidth + feather;
        var pad = (int)Math.Ceiling(outerLimit) + 1;

        var x0 = Math.Max(0, cx - pad);
        var y0 = Math.Max(0, cy - pad);
        var x1 = Math.Min(width - 1, cx + pad);
        var y1 = Math.Min(height - 1, cy + pad);
        if (x0 > x1 || y0 > y1) return;

        // Cloud Blue (#38BDF8) for left click, Coral Red (#F87171) for right click.
        double sr = isRightClick ? 248.0 : 56.0;
        double sg = isRightClick ? 113.0 : 189.0;
        double sb = isRightClick ? 113.0 : 248.0;

        var maxDistSq = outerLimit * outerLimit;
        for (var y = y0; y <= y1; y++)
        {
            var dy = y - cy;
            var dySq = dy * dy;
            var rowOff = y * width;
            for (var x = x0; x <= x1; x++)
            {
                var dx = x - cx;
                var distSq = dx * dx + dySq;
                if (distSq > maxDistSq) continue;

                var dist = Math.Sqrt(distSq);
                var ringDist = Math.Abs(dist - radius);
                double alpha;
                if (ringDist <= ringHalfWidth)
                {
                    alpha = baseAlpha;
                }
                else if (ringDist < ringHalfWidth + feather)
                {
                    var t = 1.0 - (ringDist - ringHalfWidth) / feather;
                    alpha = baseAlpha * t * t * (3.0 - 2.0 * t);
                }
                else if (dist < radius)
                {
                    // Subtle inner pulse fill
                    alpha = baseAlpha * 0.16 * (dist / Math.Max(1.0, radius));
                }
                else
                {
                    continue;
                }

                if (alpha <= 0.005) continue;
                var inv = 1.0 - alpha;
                var o = (rowOff + x) * 4;
                bgra[o] = (byte)Math.Clamp((int)Math.Round(sb * alpha + bgra[o] * inv), 0, 255);
                bgra[o + 1] = (byte)Math.Clamp((int)Math.Round(sg * alpha + bgra[o + 1] * inv), 0, 255);
                bgra[o + 2] = (byte)Math.Clamp((int)Math.Round(sr * alpha + bgra[o + 2] * inv), 0, 255);
                bgra[o + 3] = 255;
            }
        }
    }
}
