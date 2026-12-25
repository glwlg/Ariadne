using System.IO;

namespace Fancun.CaptureHost;

/// <summary>
/// Zero-dependency streaming GIF89a animated encoder with NETSCAPE2.0 infinite looping,
/// dirty-rectangle bounding-box sub-frame encoding, per-frame Median Cut 256-color quantization,
/// duplicate-frame delay coalescing, and LZW compression. Accepts top-down BGRA32 frames.
/// </summary>
internal sealed class AnimatedGifWriter : IDisposable
{
    private const int MinCodeSize = 8;
    private const int ClearCode = 1 << MinCodeSize;
    private const int EoiCode = ClearCode + 1;
    private const int MaxTableSize = 4096;

    private readonly Stream _stream;
    private readonly bool _ownsStream;
    private readonly int _width;
    private readonly int _height;
    private readonly int _frameBytes;
    private byte[]? _pendingBgra;
    private byte[]? _lastEmittedBgra;
    private int _pendingDelayMs;
    private bool _headerWritten;
    private bool _finalized;
    private bool _disposed;

    // Reusable buffers to minimize GC pressure across frames
    private readonly int[] _histCounts = new int[32768];
    private readonly long[] _histSumR = new long[32768];
    private readonly long[] _histSumG = new long[32768];
    private readonly long[] _histSumB = new long[32768];
    private readonly short[] _bucketToPalette = new short[32768];
    private readonly int[] _lzwKeys = new int[8192];
    private readonly short[] _lzwVals = new short[8192];

    public int FrameCount { get; private set; }
    public PixelRect LastDirtyRect { get; private set; }

    public AnimatedGifWriter(string path, int width, int height)
        : this(File.Open(path, FileMode.Create, FileAccess.Write, FileShare.Read), width, height, ownsStream: true)
    {
    }

    public AnimatedGifWriter(Stream stream, int width, int height, bool ownsStream = false)
    {
        if (width <= 0 || width > 65535 || height <= 0 || height > 65535)
        {
            throw new ArgumentOutOfRangeException(nameof(width), "GIF dimensions must be between 1 and 65535.");
        }
        _stream = stream;
        _ownsStream = ownsStream;
        _width = width;
        _height = height;
        _frameBytes = width * height * 4;
    }

    public void AddFrame(byte[] bgraTopDown, int delayMs)
    {
        if (_disposed || _finalized)
        {
            throw new ObjectDisposedException(nameof(AnimatedGifWriter));
        }
        if (bgraTopDown.Length < _frameBytes)
        {
            throw new ArgumentException("Frame buffer is smaller than width * height * 4.", nameof(bgraTopDown));
        }
        var clampedDelay = Math.Clamp(delayMs, 20, 60_000);

        if (!_headerWritten)
        {
            WriteHeader();
            _headerWritten = true;
        }

        // Coalesce identical consecutive frames into a longer delay on the pending frame.
        if (_pendingBgra != null &&
            _pendingDelayMs + clampedDelay <= 60_000 &&
            GifDirtyRect.Compute(_pendingBgra, bgraTopDown, _width, _height).IsEmpty)
        {
            _pendingDelayMs += clampedDelay;
            return;
        }

        if (_pendingBgra != null)
        {
            FlushPendingFrame();
        }

        _pendingBgra ??= new byte[_frameBytes];
        Buffer.BlockCopy(bgraTopDown, 0, _pendingBgra, 0, _frameBytes);
        _pendingDelayMs = clampedDelay;
    }

    public void Complete()
    {
        if (_finalized || _disposed)
        {
            return;
        }
        if (!_headerWritten)
        {
            WriteHeader();
            _headerWritten = true;
        }
        if (_pendingBgra != null)
        {
            FlushPendingFrame();
            _pendingBgra = null;
        }
        _stream.WriteByte(0x3B); // GIF trailer
        _stream.Flush();
        _finalized = true;
    }

    public void Dispose()
    {
        if (_disposed) return;
        try
        {
            if (!_finalized) Complete();
        }
        finally
        {
            _disposed = true;
            if (_ownsStream)
            {
                _stream.Dispose();
            }
        }
    }

    private void WriteHeader()
    {
        // Header: GIF89a
        _stream.Write("GIF89a"u8);
        // Logical Screen Descriptor (no global color table; each frame carries an adaptive local 256-color table)
        WriteUInt16((ushort)_width);
        WriteUInt16((ushort)_height);
        _stream.WriteByte(0x70); // Color resolution = 8 bits, no GCT
        _stream.WriteByte(0x00); // Background color index
        _stream.WriteByte(0x00); // Pixel aspect ratio

        // NETSCAPE2.0 Application Extension for infinite looping
        _stream.WriteByte(0x21);
        _stream.WriteByte(0xFF);
        _stream.WriteByte(0x0B);
        _stream.Write("NETSCAPE2.0"u8);
        _stream.WriteByte(0x03);
        _stream.WriteByte(0x01);
        WriteUInt16(0); // Loop count = 0 (infinite)
        _stream.WriteByte(0x00);
    }

    private void FlushPendingFrame()
    {
        if (_pendingBgra == null) return;

        PixelRect dirty;
        if (_lastEmittedBgra == null)
        {
            dirty = new PixelRect(0, 0, _width, _height);
            _lastEmittedBgra = new byte[_frameBytes];
        }
        else
        {
            dirty = GifDirtyRect.Compute(_lastEmittedBgra, _pendingBgra, _width, _height);
            if (dirty.IsEmpty)
            {
                // Preserve timing without bloating output if frame reverted or exceeded max single-frame delay.
                dirty = new PixelRect(0, 0, 1, 1);
            }
        }

        LastDirtyRect = dirty;
        var (paletteRgb, indices) = QuantizeSubRectMedianCut(_pendingBgra, _width, dirty);
        var delayCs = (ushort)Math.Clamp((int)Math.Round(_pendingDelayMs / 10.0), 2, 65535);

        // Graphic Control Extension
        _stream.WriteByte(0x21);
        _stream.WriteByte(0xF9);
        _stream.WriteByte(0x04);
        _stream.WriteByte(0x04); // Disposal = 1 (Do not dispose — preserves unchanged pixels outside dirty rect)
        WriteUInt16(delayCs);
        _stream.WriteByte(0x00); // Transparent color index (unused)
        _stream.WriteByte(0x00);

        // Image Descriptor for dirty sub-rectangle (with 256-color Local Color Table)
        _stream.WriteByte(0x2C);
        WriteUInt16((ushort)dirty.X);
        WriteUInt16((ushort)dirty.Y);
        WriteUInt16((ushort)dirty.Width);
        WriteUInt16((ushort)dirty.Height);
        _stream.WriteByte(0x87); // Local Color Table flag=1, size=2^(7+1)=256

        // Local Color Table (256 * 3 = 768 bytes RGB)
        _stream.Write(paletteRgb, 0, 768);

        // LZW Minimum Code Size = 8
        _stream.WriteByte(MinCodeSize);
        WriteLzwSubBlocks(indices);
        _stream.WriteByte(0x00); // Block terminator

        Buffer.BlockCopy(_pendingBgra, 0, _lastEmittedBgra, 0, _frameBytes);
        FrameCount++;
    }

    private void WriteUInt16(ushort value)
    {
        _stream.WriteByte((byte)(value & 0xFF));
        _stream.WriteByte((byte)((value >> 8) & 0xFF));
    }

    private struct ColorBin
    {
        public int Bucket;
        public byte R5;
        public byte G5;
        public byte B5;
        public int Count;
        public long SumR;
        public long SumG;
        public long SumB;
    }

    private readonly struct ColorBox
    {
        public readonly int Start;
        public readonly int Count;
        public readonly int WidestChannel;
        public readonly int MaxRange;
        public readonly int Volume;

        public ColorBox(ColorBin[] bins, int start, int count)
        {
            Start = start;
            Count = count;
            byte minR = 31, maxR = 0;
            byte minG = 31, maxG = 0;
            byte minB = 31, maxB = 0;
            var end = start + count;
            for (var i = start; i < end; i++)
            {
                var bin = bins[i];
                if (bin.R5 < minR) minR = bin.R5;
                if (bin.R5 > maxR) maxR = bin.R5;
                if (bin.G5 < minG) minG = bin.G5;
                if (bin.G5 > maxG) maxG = bin.G5;
                if (bin.B5 < minB) minB = bin.B5;
                if (bin.B5 > maxB) maxB = bin.B5;
            }
            var rRange = maxR - minR;
            var gRange = maxG - minG;
            var bRange = maxB - minB;

            if (rRange >= gRange && rRange >= bRange)
            {
                WidestChannel = 0;
                MaxRange = rRange;
            }
            else if (gRange >= bRange)
            {
                WidestChannel = 1;
                MaxRange = gRange;
            }
            else
            {
                WidestChannel = 2;
                MaxRange = bRange;
            }
            Volume = (rRange + 1) * (gRange + 1) * (bRange + 1);
        }
    }

    /// <summary>
    /// Median Cut 256-color quantizer over a dirty sub-rectangle.
    /// Splits boxes along the widest RGB channel at the channel midpoint so small saturated
    /// UI accents (buttons, highlights, badges) are never starved by large uniform backgrounds.
    /// </summary>
    private (byte[] PaletteRgb, byte[] Indices) QuantizeSubRectMedianCut(byte[] bgra, int fullWidth, PixelRect dirty)
    {
        Array.Clear(_histCounts);
        Array.Clear(_histSumR);
        Array.Clear(_histSumG);
        Array.Clear(_histSumB);
        Array.Fill(_bucketToPalette, (short)-1);

        var dirtyPixels = dirty.Width * dirty.Height;
        var step = dirtyPixels > 450_000 ? 2 : 1;

        for (var y = 0; y < dirty.Height; y++)
        {
            var rowOff = (dirty.Y + y) * fullWidth + dirty.X;
            for (var x = (y & 1) * (step - 1); x < dirty.Width; x += step)
            {
                var o = (rowOff + x) * 4;
                var b = bgra[o];
                var g = bgra[o + 1];
                var r = bgra[o + 2];
                var bucket = ((r >> 3) << 10) | ((g >> 3) << 5) | (b >> 3);
                _histCounts[bucket]++;
                _histSumR[bucket] += r;
                _histSumG[bucket] += g;
                _histSumB[bucket] += b;
            }
        }

        // Gather all populated 5-5-5 bins.
        var binCount = 0;
        for (var i = 0; i < 32768; i++)
        {
            if (_histCounts[i] > 0) binCount++;
        }

        var paletteRgb = new byte[256 * 3];
        var paletteCount = 0;

        if (binCount == 0)
        {
            paletteCount = 1;
        }
        else
        {
            var bins = new ColorBin[binCount];
            var idx = 0;
            for (var i = 0; i < 32768; i++)
            {
                var c = _histCounts[i];
                if (c <= 0) continue;
                bins[idx++] = new ColorBin
                {
                    Bucket = i,
                    R5 = (byte)((i >> 10) & 31),
                    G5 = (byte)((i >> 5) & 31),
                    B5 = (byte)(i & 31),
                    Count = c,
                    SumR = _histSumR[i],
                    SumG = _histSumG[i],
                    SumB = _histSumB[i]
                };
            }

            if (binCount <= 256)
            {
                // Exact representation: every populated 5-5-5 bin gets its own palette entry.
                for (var i = 0; i < binCount; i++)
                {
                    ref var bin = ref bins[i];
                    var pOff = paletteCount * 3;
                    paletteRgb[pOff] = (byte)(bin.SumR / bin.Count);
                    paletteRgb[pOff + 1] = (byte)(bin.SumG / bin.Count);
                    paletteRgb[pOff + 2] = (byte)(bin.SumB / bin.Count);
                    _bucketToPalette[bin.Bucket] = (short)paletteCount;
                    paletteCount++;
                }
            }
            else
            {
                var pq = new PriorityQueue<ColorBox, long>(256);
                var root = new ColorBox(bins, 0, binCount);
                pq.Enqueue(root, PriorityKey(root));

                var finalBoxes = new List<ColorBox>(256);
                while (pq.Count + finalBoxes.Count < 256 && pq.Count > 0)
                {
                    var box = pq.Dequeue();
                    if (box.Count <= 1 || box.MaxRange == 0)
                    {
                        finalBoxes.Add(box);
                        continue;
                    }

                    var channel = box.WidestChannel;
                    Array.Sort(bins, box.Start, box.Count, channel switch
                    {
                        0 => BinComparerR,
                        1 => BinComparerG,
                        _ => BinComparerB
                    });

                    // Split at the geometric midpoint of the widest channel so small saturated
                    // colors separate cleanly from large uniform backgrounds.
                    var minVal = ChannelValue(bins[box.Start], channel);
                    var maxVal = ChannelValue(bins[box.Start + box.Count - 1], channel);
                    var midVal = (minVal + maxVal) / 2;

                    var splitOffset = 1;
                    while (splitOffset < box.Count - 1 && ChannelValue(bins[box.Start + splitOffset], channel) <= midVal)
                    {
                        splitOffset++;
                    }

                    var left = new ColorBox(bins, box.Start, splitOffset);
                    var right = new ColorBox(bins, box.Start + splitOffset, box.Count - splitOffset);
                    pq.Enqueue(left, PriorityKey(left));
                    pq.Enqueue(right, PriorityKey(right));
                }

                while (pq.Count > 0)
                {
                    finalBoxes.Add(pq.Dequeue());
                }

                foreach (var box in finalBoxes)
                {
                    if (paletteCount >= 256) break;
                    long total = 0, sr = 0, sg = 0, sb = 0;
                    var end = box.Start + box.Count;
                    for (var i = box.Start; i < end; i++)
                    {
                        ref var bin = ref bins[i];
                        total += bin.Count;
                        sr += bin.SumR;
                        sg += bin.SumG;
                        sb += bin.SumB;
                        _bucketToPalette[bin.Bucket] = (short)paletteCount;
                    }
                    var pOff = paletteCount * 3;
                    if (total > 0)
                    {
                        paletteRgb[pOff] = (byte)(sr / total);
                        paletteRgb[pOff + 1] = (byte)(sg / total);
                        paletteRgb[pOff + 2] = (byte)(sb / total);
                    }
                    paletteCount++;
                }
            }
        }

        if (paletteCount == 0) paletteCount = 1;

        var indices = new byte[dirtyPixels];
        var outIdx = 0;
        for (var y = 0; y < dirty.Height; y++)
        {
            var rowOff = (dirty.Y + y) * fullWidth + dirty.X;
            for (var x = 0; x < dirty.Width; x++)
            {
                var o = (rowOff + x) * 4;
                var b = bgra[o];
                var g = bgra[o + 1];
                var r = bgra[o + 2];
                var bucket = ((r >> 3) << 10) | ((g >> 3) << 5) | (b >> 3);
                var cached = _bucketToPalette[bucket];
                if (cached >= 0)
                {
                    indices[outIdx++] = (byte)cached;
                    continue;
                }
                var nearest = FindNearestPaletteIndex(paletteRgb, paletteCount, r, g, b);
                _bucketToPalette[bucket] = (short)nearest;
                indices[outIdx++] = (byte)nearest;
            }
        }

        return (paletteRgb, indices);
    }

    private static long PriorityKey(ColorBox box)
    {
        if (box.Count <= 1 || box.MaxRange == 0) return 0;
        // Negate for max-heap behavior: prioritize widest range first, then color-space volume.
        return -(((long)box.MaxRange << 20) | (uint)Math.Min(box.Volume, 0xFFFFF));
    }

    private static int ChannelValue(ColorBin bin, int channel) => channel switch
    {
        0 => bin.R5,
        1 => bin.G5,
        _ => bin.B5
    };

    private static readonly IComparer<ColorBin> BinComparerR = Comparer<ColorBin>.Create(static (a, b) => a.R5.CompareTo(b.R5));
    private static readonly IComparer<ColorBin> BinComparerG = Comparer<ColorBin>.Create(static (a, b) => a.G5.CompareTo(b.G5));
    private static readonly IComparer<ColorBin> BinComparerB = Comparer<ColorBin>.Create(static (a, b) => a.B5.CompareTo(b.B5));

    private static int FindNearestPaletteIndex(byte[] paletteRgb, int count, byte r, byte g, byte b)
    {
        var bestIdx = 0;
        var bestDist = int.MaxValue;
        for (var i = 0; i < count; i++)
        {
            var o = i * 3;
            var dr = r - paletteRgb[o];
            var dg = g - paletteRgb[o + 1];
            var db = b - paletteRgb[o + 2];
            var dist = dr * dr + dg * dg + db * db;
            if (dist < bestDist)
            {
                bestDist = dist;
                bestIdx = i;
                if (dist == 0) break;
            }
        }
        return bestIdx;
    }

    private void WriteLzwSubBlocks(byte[] indices)
    {
        var subBlock = new byte[255];
        var subLen = 0;
        var bitBuf = 0;
        var bitCount = 0;

        void EmitCode(int code, int widthBits)
        {
            bitBuf |= code << bitCount;
            bitCount += widthBits;
            while (bitCount >= 8)
            {
                subBlock[subLen++] = (byte)(bitBuf & 0xFF);
                bitBuf >>= 8;
                bitCount -= 8;
                if (subLen == 255)
                {
                    _stream.WriteByte(255);
                    _stream.Write(subBlock, 0, 255);
                    subLen = 0;
                }
            }
        }

        const int HashSize = 8192;
        const int HashMask = HashSize - 1;
        Array.Fill(_lzwKeys, -1);

        var codeSize = MinCodeSize + 1;
        var nextCode = EoiCode + 1;
        var maxCodeForSize = 1 << codeSize;

        EmitCode(ClearCode, codeSize);

        if (indices.Length > 0)
        {
            var prefix = (int)indices[0];
            for (var i = 1; i < indices.Length; i++)
            {
                var k = (int)indices[i];
                var key = (prefix << 8) | k;
                var slot = ((key * 2654435761u) >> 19) & HashMask;
                var found = -1;
                while (_lzwKeys[slot] != -1)
                {
                    if (_lzwKeys[slot] == key)
                    {
                        found = _lzwVals[slot];
                        break;
                    }
                    slot = (slot + 1) & HashMask;
                }

                if (found >= 0)
                {
                    prefix = found;
                    continue;
                }

                EmitCode(prefix, codeSize);

                if (nextCode < MaxTableSize)
                {
                    _lzwKeys[slot] = key;
                    _lzwVals[slot] = (short)nextCode;
                    nextCode++;
                    if (nextCode > maxCodeForSize && codeSize < 12)
                    {
                        codeSize++;
                        maxCodeForSize = 1 << codeSize;
                    }
                }
                else
                {
                    EmitCode(ClearCode, codeSize);
                    Array.Fill(_lzwKeys, -1);
                    codeSize = MinCodeSize + 1;
                    nextCode = EoiCode + 1;
                    maxCodeForSize = 1 << codeSize;
                }

                prefix = k;
            }

            EmitCode(prefix, codeSize);
        }

        EmitCode(EoiCode, codeSize);

        if (bitCount > 0)
        {
            subBlock[subLen++] = (byte)(bitBuf & 0xFF);
        }
        if (subLen > 0)
        {
            _stream.WriteByte((byte)subLen);
            _stream.Write(subBlock, 0, subLen);
        }
    }
}
