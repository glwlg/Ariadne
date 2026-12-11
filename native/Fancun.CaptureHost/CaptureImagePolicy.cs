namespace Fancun.CaptureHost;

internal static class CaptureImagePolicy
{
    public const int DefaultQuality = 90;
    // 1 MiB raw stays around 1.33 MiB after base64 encoding, well under agent upload limits.
    public const int TargetMaxPngBytes = 1024 * 1024;
    public const int MinQuantizePngBytes = 8 * 1024;
    public const double MinQuantizePsnrDb = 33.0;
    private static readonly int[] MaxLongEdgeSteps = [2048, 1600, 1280];

    public static int NormalizeQuality(int quality)
    {
        return quality <= 0 ? DefaultQuality : Math.Clamp(quality, 1, 100);
    }

    public static bool ShouldCompressForSize(int quality)
    {
        return NormalizeQuality(quality) < 100;
    }

    public static bool IsJpegPath(string? path)
    {
        if (string.IsNullOrWhiteSpace(path))
        {
            return false;
        }
        var ext = System.IO.Path.GetExtension(path.Trim());
        return ext.Equals(".jpg", StringComparison.OrdinalIgnoreCase)
            || ext.Equals(".jpeg", StringComparison.OrdinalIgnoreCase);
    }

    public static bool ShouldCompressOverlayPng(string action, string? savedPath, OverlayClipboardMode clipboardMode, int quality)
    {
        if (!ShouldCompressForSize(quality))
        {
            return false;
        }
        if (action == "qr" || action == "ocr")
        {
            return false;
        }
        if (action == "save_as" && clipboardMode == OverlayClipboardMode.None && IsJpegPath(savedPath))
        {
            return false;
        }
        return true;
    }

    public static int NextMaxLongEdge(int width, int height, int encodedBytes, int quality)
    {
        if (!ShouldCompressForSize(quality) || encodedBytes <= TargetMaxPngBytes)
        {
            return 0;
        }
        var longEdge = Math.Max(width, height);
        foreach (var step in MaxLongEdgeSteps)
        {
            if (longEdge > step)
            {
                return step;
            }
        }
        return 0;
    }

    public static (int Width, int Height) FitLongEdge(int width, int height, int maxLongEdge)
    {
        if (width <= 0 || height <= 0 || maxLongEdge <= 0)
        {
            return (Math.Max(1, width), Math.Max(1, height));
        }
        var longEdge = Math.Max(width, height);
        if (longEdge <= maxLongEdge)
        {
            return (width, height);
        }
        var scale = (double)maxLongEdge / longEdge;
        return (
            Math.Max(1, (int)Math.Round(width * scale)),
            Math.Max(1, (int)Math.Round(height * scale)));
    }

    // Undithered 6-bit RGB median-cut PNG-8 quantization keeps UI text razor-sharp while shrinking PNGs 60-75%.
    public static bool TryQuantizeBgr24ToIndexed8(
        byte[] bgr24,
        int width,
        int height,
        int stride,
        out byte[] indices,
        out byte[] paletteRgb,
        out double psnrDb)
    {
        indices = Array.Empty<byte>();
        paletteRgb = Array.Empty<byte>();
        psnrDb = 0;
        if (width <= 0 || height <= 0 || stride < width * 3 || bgr24.Length < stride * height)
        {
            return false;
        }

        const int bits = 6;
        const int shift = 8 - bits;
        const int bucketCount = 1 << (bits * 3);

        var counts = new int[bucketCount];
        var rSums = new long[bucketCount];
        var gSums = new long[bucketCount];
        var bSums = new long[bucketCount];
        var used = new List<int>(4096);

        for (var y = 0; y < height; y++)
        {
            var row = y * stride;
            for (var x = 0; x < width; x++)
            {
                var p = row + x * 3;
                var b = bgr24[p];
                var g = bgr24[p + 1];
                var r = bgr24[p + 2];
                var idx = ((r >> shift) << (bits * 2)) | ((g >> shift) << bits) | (b >> shift);
                if (counts[idx] == 0)
                {
                    used.Add(idx);
                }
                counts[idx]++;
                rSums[idx] += r;
                gSums[idx] += g;
                bSums[idx] += b;
            }
        }

        var entries = new HistEntry[used.Count];
        for (var i = 0; i < used.Count; i++)
        {
            var bucket = used[i];
            var c = counts[bucket];
            entries[i] = new HistEntry(
                bucket,
                (byte)((rSums[bucket] + c / 2) / c),
                (byte)((gSums[bucket] + c / 2) / c),
                (byte)((bSums[bucket] + c / 2) / c),
                c);
        }

        var boxes = new List<ColorBox>(256) { MakeBox(entries, 0, entries.Length) };
        while (boxes.Count < 256)
        {
            var best = -1;
            var bestScore = 0.0;
            var prioritizeSpread = boxes.Count >= 192;
            for (var i = 0; i < boxes.Count; i++)
            {
                var box = boxes[i];
                var span = box.MaxSpan();
                if (box.Length <= 1 || span == 0)
                {
                    continue;
                }
                var score = prioritizeSpread
                    ? (double)span
                    : (double)span * span * Math.Sqrt(box.Total);
                if (score > bestScore)
                {
                    bestScore = score;
                    best = i;
                }
            }
            if (best < 0)
            {
                break;
            }
            var (left, right) = SplitBox(entries, boxes[best]);
            boxes[best] = left;
            boxes.Add(right);
        }

        var palCount = boxes.Count;
        paletteRgb = new byte[palCount * 3];
        var pr = new int[palCount];
        var pg = new int[palCount];
        var pb = new int[palCount];
        var lut = new byte[bucketCount];

        for (var i = 0; i < palCount; i++)
        {
            var box = boxes[i];
            long rSum = 0, gSum = 0, bSum = 0, total = 0;
            for (var k = box.Start; k < box.Start + box.Length; k++)
            {
                var e = entries[k];
                rSum += (long)e.R * e.Count;
                gSum += (long)e.G * e.Count;
                bSum += (long)e.B * e.Count;
                total += e.Count;
                lut[e.Bucket] = (byte)i;
            }
            var cr = total > 0 ? (int)((rSum + total / 2) / total) : 0;
            var cg = total > 0 ? (int)((gSum + total / 2) / total) : 0;
            var cb = total > 0 ? (int)((bSum + total / 2) / total) : 0;
            pr[i] = cr;
            pg[i] = cg;
            pb[i] = cb;
            paletteRgb[i * 3] = (byte)cr;
            paletteRgb[i * 3 + 1] = (byte)cg;
            paletteRgb[i * 3 + 2] = (byte)cb;
        }

        for (var i = 0; i < entries.Length; i++)
        {
            var e = entries[i];
            int r = e.R, g = e.G, b = e.B;
            int bestIdx = lut[e.Bucket];
            int dr0 = r - pr[bestIdx], dg0 = g - pg[bestIdx], db0 = b - pb[bestIdx];
            var bestDist = dr0 * dr0 * 2 + dg0 * dg0 * 4 + db0 * db0;
            for (var j = 0; j < palCount; j++)
            {
                int dr = r - pr[j], dg = g - pg[j], db = b - pb[j];
                var d = dr * dr * 2 + dg * dg * 4 + db * db;
                if (d < bestDist)
                {
                    bestDist = d;
                    bestIdx = j;
                    if (d == 0)
                    {
                        break;
                    }
                }
            }
            lut[e.Bucket] = (byte)bestIdx;
        }

        indices = new byte[width * height];
        long sse = 0;
        for (var y = 0; y < height; y++)
        {
            var row = y * stride;
            var dstRow = y * width;
            for (var x = 0; x < width; x++)
            {
                var p = row + x * 3;
                var b = bgr24[p];
                var g = bgr24[p + 1];
                var r = bgr24[p + 2];
                var idx = ((r >> shift) << (bits * 2)) | ((g >> shift) << bits) | (b >> shift);
                var pi = lut[idx];
                indices[dstRow + x] = pi;
                var dr = r - pr[pi];
                var dg = g - pg[pi];
                var db = b - pb[pi];
                sse += dr * dr + dg * dg + db * db;
            }
        }

        var mse = (double)sse / ((double)width * height * 3.0);
        psnrDb = mse <= 0 ? 99.9 : 10.0 * Math.Log10(255.0 * 255.0 / mse);
        return psnrDb >= MinQuantizePsnrDb;
    }

    private readonly struct HistEntry(int bucket, byte r, byte g, byte b, int count)
    {
        public readonly int Bucket = bucket;
        public readonly byte R = r;
        public readonly byte G = g;
        public readonly byte B = b;
        public readonly int Count = count;
    }

    private readonly struct ColorBox(int start, int length, byte rMin, byte rMax, byte gMin, byte gMax, byte bMin, byte bMax, long total)
    {
        public readonly int Start = start;
        public readonly int Length = length;
        public readonly byte RMin = rMin;
        public readonly byte RMax = rMax;
        public readonly byte GMin = gMin;
        public readonly byte GMax = gMax;
        public readonly byte BMin = bMin;
        public readonly byte BMax = bMax;
        public readonly long Total = total;

        public int MaxSpan()
        {
            int dr = RMax - RMin, dg = GMax - GMin, db = BMax - BMin;
            if (dg >= dr && dg >= db) return dg;
            return dr >= db ? dr : db;
        }
    }

    private static ColorBox MakeBox(HistEntry[] entries, int start, int length)
    {
        byte rMin = 255, rMax = 0, gMin = 255, gMax = 0, bMin = 255, bMax = 0;
        long total = 0;
        for (var i = start; i < start + length; i++)
        {
            var e = entries[i];
            if (e.R < rMin) rMin = e.R;
            if (e.R > rMax) rMax = e.R;
            if (e.G < gMin) gMin = e.G;
            if (e.G > gMax) gMax = e.G;
            if (e.B < bMin) bMin = e.B;
            if (e.B > bMax) bMax = e.B;
            total += e.Count;
        }
        return new ColorBox(start, length, rMin, rMax, gMin, gMax, bMin, bMax, total);
    }

    private static (ColorBox Left, ColorBox Right) SplitBox(HistEntry[] entries, ColorBox box)
    {
        int dr = box.RMax - box.RMin, dg = box.GMax - box.GMin, db = box.BMax - box.BMin;
        Comparison<HistEntry> cmp = dg >= dr && dg >= db
            ? static (a, b) => a.G.CompareTo(b.G)
            : dr >= db
                ? static (a, b) => a.R.CompareTo(b.R)
                : static (a, b) => a.B.CompareTo(b.B);
        Array.Sort(entries, box.Start, box.Length, Comparer<HistEntry>.Create(cmp));

        var half = box.Total / 2;
        long acc = 0;
        var mid = 1;
        for (var i = 0; i < box.Length - 1; i++)
        {
            acc += entries[box.Start + i].Count;
            mid = i + 1;
            if (acc >= half)
            {
                break;
            }
        }
        return (
            MakeBox(entries, box.Start, mid),
            MakeBox(entries, box.Start + mid, box.Length - mid));
    }
}
