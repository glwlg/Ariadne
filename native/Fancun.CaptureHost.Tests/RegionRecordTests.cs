using System.Runtime.InteropServices;
using System.Text;

namespace Fancun.CaptureHost;

internal static class RegionRecordTests
{
    public static void Run()
    {
        TestEvenRectNormalization();
        TestBitrateAndFormatting();
        TestModeCycling();
        TestAudioMixerSaturation();
        TestClickRippleRenderer();
        TestAnimatedGifDirtyRectAndCoalescing();
        TestAnimatedGifMedianCutPreservesSmallAccentColor();
    }

    private static void TestEvenRectNormalization()
    {
        var monitors = new List<PixelRect>
        {
            new(0, 0, 1920, 1080)
        };

        var odd = RegionRecordPolicy.NormalizeEvenRect(new PixelRect(100, 100, 791, 303), monitors);
        AssertEqual(792, odd.Width, "odd width rounds up to even for H.264");
        AssertEqual(304, odd.Height, "odd height rounds up to even for H.264");
        AssertEqual(100, odd.X, "in-bounds X preserved");
        AssertEqual(100, odd.Y, "in-bounds Y preserved");

        var edge = RegionRecordPolicy.NormalizeEvenRect(new PixelRect(1910, 1070, 50, 50), monitors);
        AssertEqual(true, edge.Right <= 1920 && edge.Bottom <= 1080, "clamps to monitor right/bottom edge");
        AssertEqual(0, edge.Width & 1, "clamped width stays even");
        AssertEqual(0, edge.Height & 1, "clamped height stays even");

        var tiny = RegionRecordPolicy.NormalizeEvenRect(new PixelRect(10, 10, 5, 7), monitors);
        AssertEqual(RegionRecordPolicy.MinRecordDimension, tiny.Width, "enforces minimum width");
        AssertEqual(RegionRecordPolicy.MinRecordDimension, tiny.Height, "enforces minimum height");
    }

    private static void TestBitrateAndFormatting()
    {
        var smallBr = RegionRecordPolicy.EstimateMp4Bitrate(200, 200, 15);
        AssertEqual(1_500_000u, smallBr, "small region clamps to minimum bitrate");

        var bigBr = RegionRecordPolicy.EstimateMp4Bitrate(3840, 2160, 60);
        AssertEqual(12_000_000u, bigBr, "4K 60fps clamps to maximum bitrate");

        AssertEqual("00:05", RegionRecordPolicy.FormatDuration(TimeSpan.FromSeconds(5)), "formats short duration");
        AssertEqual("02:15", RegionRecordPolicy.FormatDuration(TimeSpan.FromSeconds(135)), "formats multi-minute duration");
        AssertEqual("512 B", RegionRecordPolicy.FormatFileSize(512), "formats bytes");
        AssertEqual("2.0 KB", RegionRecordPolicy.FormatFileSize(2048), "formats kilobytes");

        var dt = new DateTime(2026, 12, 22, 15, 30, 45);
        var mp4Path = RegionRecordPolicy.BuildOutputPath("/tmp/test-rec", RegionRecordFormat.Mp4, dt);
        AssertEqual(true, mp4Path.EndsWith("Fancun_Rec_20261222_153045.mp4", StringComparison.Ordinal), "mp4 filename timestamp");
        var gifPath = RegionRecordPolicy.BuildOutputPath("/tmp/test-rec", RegionRecordFormat.Gif, dt);
        AssertEqual(true, gifPath.EndsWith("Fancun_Rec_20261222_153045.gif", StringComparison.Ordinal), "gif filename timestamp");
    }

    private static void TestModeCycling()
    {
        AssertEqual(RegionRecordAudioMode.System, RegionRecordPolicy.NextAudioMode(RegionRecordAudioMode.None), "audio none->system");
        AssertEqual(RegionRecordAudioMode.Microphone, RegionRecordPolicy.NextAudioMode(RegionRecordAudioMode.System), "audio system->mic");
        AssertEqual(RegionRecordAudioMode.SystemAndMicrophone, RegionRecordPolicy.NextAudioMode(RegionRecordAudioMode.Microphone), "audio mic->both");
        AssertEqual(RegionRecordAudioMode.None, RegionRecordPolicy.NextAudioMode(RegionRecordAudioMode.SystemAndMicrophone), "audio both->none");

        AssertEqual(RegionRecordCursorMode.CursorOnly, RegionRecordPolicy.NextCursorMode(RegionRecordCursorMode.CursorAndRipple), "cursor ripple->only");
        AssertEqual(RegionRecordCursorMode.Hidden, RegionRecordPolicy.NextCursorMode(RegionRecordCursorMode.CursorOnly), "cursor only->hidden");
        AssertEqual(RegionRecordCursorMode.CursorAndRipple, RegionRecordPolicy.NextCursorMode(RegionRecordCursorMode.Hidden), "cursor hidden->ripple");
    }

    private static void TestAudioMixerSaturation()
    {
        short[] samplesA = [25000, -25000, 1000, 500];
        short[] samplesB = [20000, -20000, -400];
        var bytesA = MemoryMarshal.AsBytes(samplesA.AsSpan()).ToArray();
        var bytesB = MemoryMarshal.AsBytes(samplesB.AsSpan()).ToArray();
        var dest = new byte[bytesA.Length];

        var written = AudioMixer.MixPcm16Stereo(bytesA, bytesB, dest);
        AssertEqual(8, written, "mixes full max length of both streams");

        var mixed = MemoryMarshal.Cast<byte, short>(dest);
        AssertEqual(short.MaxValue, mixed[0], "positive overflow clamps to short.MaxValue");
        AssertEqual(short.MinValue, mixed[1], "negative overflow clamps to short.MinValue");
        AssertEqual((short)600, mixed[2], "normal signed sum preserved");
        AssertEqual((short)500, mixed[3], "trailing sample from longer stream preserved");
    }

    private static void TestClickRippleRenderer()
    {
        const int w = 64;
        const int h = 64;
        var bufLeft = new byte[w * h * 4];
        for (var i = 0; i < bufLeft.Length; i += 4)
        {
            bufLeft[i] = 20;
            bufLeft[i + 1] = 20;
            bufLeft[i + 2] = 20;
            bufLeft[i + 3] = 255;
        }
        var bufRight = (byte[])bufLeft.Clone();

        // At progress=0.25, eased = 1 - 0.75^2.2 ≈ 0.469, radius ≈ 16.3px -> pixel (32 + 16, 32) is on the ring!
        ClickRippleRenderer.DrawRingBgra(bufLeft, w, h, 32, 32, 0.25, isRightClick: false);
        ClickRippleRenderer.DrawRingBgra(bufRight, w, h, 32, 32, 0.25, isRightClick: true);

        var ringOff = (32 * w + 48) * 4;
        AssertEqual(true, bufLeft[ringOff] > bufLeft[ringOff + 2] + 40, "left-click ripple renders sky-blue ring (B > R)");
        AssertEqual(true, bufRight[ringOff + 2] > bufRight[ringOff] + 40, "right-click ripple renders coral-red ring (R > B)");

        // Corner (0, 0) must stay untouched
        AssertEqual((byte)20, bufLeft[0], "pixels outside ripple bounding box remain untouched");
    }

    private static void TestAnimatedGifDirtyRectAndCoalescing()
    {
        const int w = 64;
        const int h = 48;
        var frameA = new byte[w * h * 4];
        for (var y = 0; y < h; y++)
        {
            for (var x = 0; x < w; x++)
            {
                var o = (y * w + x) * 4;
                frameA[o] = (byte)(x * 3);
                frameA[o + 1] = (byte)(y * 4);
                frameA[o + 2] = 180;
                frameA[o + 3] = 255;
            }
        }

        // Only mutate a small 10x8 patch at (14, 9)
        var frameB = (byte[])frameA.Clone();
        for (var y = 9; y < 17; y++)
        {
            for (var x = 14; x < 24; x++)
            {
                var o = (y * w + x) * 4;
                frameB[o] = 20;
                frameB[o + 1] = 200;
                frameB[o + 2] = 240;
            }
        }

        var dirty = GifDirtyRect.Compute(frameA, frameB, w, h);
        AssertEqual(new PixelRect(14, 9, 10, 8), dirty, "dirty rect matches exact changed sub-rectangle");
        AssertEqual(true, GifDirtyRect.Compute(frameA, frameA, w, h).IsEmpty, "identical frames produce empty dirty rect");

        using var ms = new MemoryStream();
        using (var writer = new AnimatedGifWriter(ms, w, h, ownsStream: false))
        {
            writer.AddFrame(frameA, 80);
            writer.AddFrame(frameA, 80); // Identical frame coalesces
            writer.AddFrame(frameB, 100);
            writer.Complete();
            AssertEqual(2, writer.FrameCount, "duplicate consecutive frames coalesce into a single GIF frame");
            AssertEqual(new PixelRect(14, 9, 10, 8), writer.LastDirtyRect, "second GIF frame encodes only dirty sub-rectangle");
        }

        var data = ms.ToArray();
        AssertEqual("GIF89a", Encoding.ASCII.GetString(data, 0, 6), "valid GIF89a header");
        AssertEqual(true, Encoding.ASCII.GetString(data).Contains("NETSCAPE2.0", StringComparison.Ordinal), "contains NETSCAPE2.0 infinite loop block");
        AssertEqual((byte)0x3B, data[^1], "ends with GIF trailer 0x3B");
    }

    private static void TestAnimatedGifMedianCutPreservesSmallAccentColor()
    {
        // Build a 64x64 frame with >300 distinct cool background shades plus a tiny 4x4 pure-red accent (240, 20, 20).
        // Popularity quantization would drop the tiny red accent; Median Cut must preserve a red entry in the LCT.
        const int w = 64;
        const int h = 64;
        var frame = new byte[w * h * 4];
        for (var y = 0; y < h; y++)
        {
            for (var x = 0; x < w; x++)
            {
                var o = (y * w + x) * 4;
                // Generate >300 distinct 5-5-5 cool blue/gray bins
                frame[o] = (byte)(120 + (x % 32) * 4);
                frame[o + 1] = (byte)(100 + (y % 32) * 4);
                frame[o + 2] = (byte)(40 + ((x + y) % 16) * 4);
                frame[o + 3] = 255;
            }
        }
        // Paint tiny 4x4 bright red accent (only 16 pixels out of 4096!)
        for (var y = 2; y < 6; y++)
        {
            for (var x = 2; x < 6; x++)
            {
                var o = (y * w + x) * 4;
                frame[o] = 20;
                frame[o + 1] = 20;
                frame[o + 2] = 240;
            }
        }

        using var ms = new MemoryStream();
        using (var writer = new AnimatedGifWriter(ms, w, h, ownsStream: false))
        {
            writer.AddFrame(frame, 100);
            writer.Complete();
        }

        var data = ms.ToArray();
        // Locate Image Descriptor (0x2C) after header + NETSCAPE + GCE; LCT starts at imgDesc + 10 (768 bytes)
        var imgIdx = Array.IndexOf(data, (byte)0x2C, 30);
        AssertEqual(true, imgIdx > 0 && imgIdx + 10 + 768 < data.Length, "found GIF image descriptor and 256-color LCT");
        var lctStart = imgIdx + 10;
        var foundRed = false;
        for (var i = 0; i < 256; i++)
        {
            var r = data[lctStart + i * 3];
            var g = data[lctStart + i * 3 + 1];
            var b = data[lctStart + i * 3 + 2];
            if (r >= 200 && g <= 60 && b <= 60)
            {
                foundRed = true;
                break;
            }
        }
        AssertEqual(true, foundRed, "Median Cut preserves small saturated red accent against 300+ background shades");
    }

    private static void AssertEqual<T>(T expected, T actual, string behavior)
    {
        if (!EqualityComparer<T>.Default.Equals(expected, actual))
        {
            throw new InvalidOperationException($"{behavior}: expected {expected}, got {actual}");
        }
    }
}
