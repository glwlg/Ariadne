namespace Fancun.CaptureHost;

internal static class ScrollCaptureTests
{
    public static void Run()
    {
        TestExactMultiScreenStitching();
        TestStickyHeaderAndFooter();
        TestMovingScrollbarIgnored();
        TestBlankTailRecovery();
        TestStaticFrameWithBlinkingCaret();
        TestFixedWallpaperAndFloatingDatePill();
        TestAdaptiveWheelScaling();
    }

    private static void TestExactMultiScreenStitching()
    {
        const int width = 320;
        const int viewHeight = 200;
        const int docHeight = 680;
        var doc = BuildSyntheticDocument(width, docHeight);

        var stitcher = new ScrollCaptureStitcher(width, viewHeight);
        int[] offsets = [0, 95, 190, 310, 420, 480];
        foreach (var y in offsets)
        {
            var frame = SliceDocument(doc, width, y, viewHeight);
            var res = stitcher.TryAppendFrame(frame);
            var expectedStatus = y == 0 ? ScrollAppendStatus.FirstFrame : ScrollAppendStatus.Stitched;
            AssertEqual(expectedStatus, res.Status, $"frame at y={y} should stitch cleanly");
        }

        AssertEqual(docHeight, stitcher.TotalHeight, "total stitched height matches full document height");
        var bgr24 = stitcher.BuildFinalBgr24(out var outW, out var outH, out var stride);
        AssertEqual(width, outW, "stitched width matches");
        AssertEqual(docHeight, outH, "stitched height matches");

        // Spot check rows across every stitched seam.
        int[] checkRows = [10, 95, 150, 290, 410, 550, 670];
        foreach (var y in checkRows)
        {
            var docOff = (y * width + 60) * 4;
            var outOff = y * stride + 60 * 3;
            AssertEqual(doc[docOff], bgr24[outOff], $"blue channel exact match at y={y}");
            AssertEqual(doc[docOff + 1], bgr24[outOff + 1], $"green channel exact match at y={y}");
            AssertEqual(doc[docOff + 2], bgr24[outOff + 2], $"red channel exact match at y={y}");
        }
    }

    private static void TestStickyHeaderAndFooter()
    {
        const int width = 300;
        const int viewHeight = 240;
        const int headerH = 32;
        const int footerH = 28;
        const int bodyViewH = viewHeight - headerH - footerH;
        const int totalBodyH = 440;

        var header = BuildTexturedBanner(width, headerH, seed: 11);
        var footer = BuildTexturedBanner(width, footerH, seed: 29);
        var body = BuildSyntheticDocument(width, totalBodyH);

        var stitcher = new ScrollCaptureStitcher(width, viewHeight);
        int[] scrollPositions = [0, 85, 175, 260];
        foreach (var scrollY in scrollPositions)
        {
            var frame = ComposeWithStickyChrome(width, viewHeight, header, headerH, footer, footerH, body, scrollY, bodyViewH);
            var res = stitcher.TryAppendFrame(frame);
            var expectedStatus = scrollY == 0 ? ScrollAppendStatus.FirstFrame : ScrollAppendStatus.Stitched;
            AssertEqual(expectedStatus, res.Status, $"sticky frame scrollY={scrollY} stitches cleanly");
        }

        var expectedTotal = headerH + totalBodyH + footerH;
        AssertEqual(expectedTotal, stitcher.TotalHeight, "sticky header & footer appear once each without duplication");

        var bgr24 = stitcher.BuildFinalBgr24(out _, out var outH, out var stride);
        AssertEqual(expectedTotal, outH, "final bgr24 height matches header + body + footer");

        // Verify top sticky header row and bottom sticky footer row are intact.
        AssertEqual(header[(10 * width + 50) * 4], bgr24[10 * stride + 50 * 3], "top sticky header preserved");
        var footerRowInOut = expectedTotal - footerH + 10;
        AssertEqual(footer[(10 * width + 50) * 4], bgr24[footerRowInOut * stride + 50 * 3], "bottom sticky footer preserved once at end");
    }

    private static void TestMovingScrollbarIgnored()
    {
        const int width = 320;
        const int viewHeight = 220;
        var doc = BuildSyntheticDocument(width, 500);
        var stitcher = new ScrollCaptureStitcher(width, viewHeight);

        var f0 = SliceDocument(doc, width, 0, viewHeight);
        PaintScrollbarThumb(f0, width, thumbTop: 10, thumbHeight: 50);
        stitcher.TryAppendFrame(f0);

        var f1 = SliceDocument(doc, width, 100, viewHeight);
        PaintScrollbarThumb(f1, width, thumbTop: 95, thumbHeight: 50);
        var r1 = stitcher.TryAppendFrame(f1);

        AssertEqual(ScrollAppendStatus.Stitched, r1.Status, "moving right scrollbar does not break alignment");
        AssertEqual(100, r1.DeltaY, "exact delta measured despite moving scrollbar");
    }

    private static void TestBlankTailRecovery()
    {
        const int width = 300;
        const int viewHeight = 240;
        var doc = BuildSyntheticDocument(width, 460);
        // Overwrite a 90px solid white blank gap in the lower portion of frame 0.
        for (var y = 145; y < 235; y++)
        {
            for (var x = 0; x < width; x++)
            {
                var p = (y * width + x) * 4;
                doc[p] = 255;
                doc[p + 1] = 255;
                doc[p + 2] = 255;
                doc[p + 3] = 255;
            }
        }

        var stitcher = new ScrollCaptureStitcher(width, viewHeight);
        stitcher.TryAppendFrame(SliceDocument(doc, width, 0, viewHeight));
        var r1 = stitcher.TryAppendFrame(SliceDocument(doc, width, 70, viewHeight));

        AssertEqual(ScrollAppendStatus.Stitched, r1.Status, "anchor walks up past blank tail to textured region");
        AssertEqual(70, r1.DeltaY, "exact shift recovered even with solid white bottom strip");
    }

    private static void TestStaticFrameWithBlinkingCaret()
    {
        const int width = 320;
        const int viewHeight = 220;
        var doc = BuildSyntheticDocument(width, 300);
        var stitcher = new ScrollCaptureStitcher(width, viewHeight);

        var f0 = SliceDocument(doc, width, 0, viewHeight);
        var f1 = (byte[])f0.Clone();
        // Flip a 2x14 pixel blinking cursor inside frame 1.
        for (var y = 80; y < 94; y++)
        {
            for (var x = 100; x < 102; x++)
            {
                var p = (y * width + x) * 4;
                f1[p] = (byte)(255 - f1[p]);
                f1[p + 1] = (byte)(255 - f1[p + 1]);
                f1[p + 2] = (byte)(255 - f1[p + 2]);
            }
        }

        stitcher.TryAppendFrame(f0);
        var res = stitcher.TryAppendFrame(f1);
        AssertEqual(ScrollAppendStatus.Static, res.Status, "tiny blinking caret still detected as bottom/static");
    }

    private static void TestFixedWallpaperAndFloatingDatePill()
    {
        // Simulates Telegram Desktop: busy stationary doodle wallpaper (60% of area) + scrolling chat bubbles + floating top date pill.
        const int width = 400;
        const int viewHeight = 320;
        const int docHeight = 960;

        var wallpaper = new byte[width * viewHeight * 4];
        for (var y = 0; y < viewHeight; y++)
        {
            for (var x = 0; x < width; x++)
            {
                var p = (y * width + x) * 4;
                var doodle = ((x * 7 + y * 13) % 37 == 0) || ((x / 18 + y / 18) % 2 == 0 && (x % 18 == 3 || y % 18 == 5));
                wallpaper[p] = doodle ? (byte)145 : (byte)185;
                wallpaper[p + 1] = doodle ? (byte)178 : (byte)212;
                wallpaper[p + 2] = doodle ? (byte)150 : (byte)190;
                wallpaper[p + 3] = 255;
            }
        }

        // Foreground chat bubbles document (alpha = 255 on bubble pixels, 0 on transparent wallpaper pixels).
        var fg = new byte[width * docHeight * 4];
        var rng = new Random(42);
        var by = 24;
        for (var msg = 0; msg < 12 && by + 70 < docHeight; msg++)
        {
            var bh = 54 + (msg * 17) % 36;
            var bw = 160 + (msg * 31) % 90;
            var bx = msg % 3 == 0 ? width - bw - 28 : 16;
            for (var y = by; y < by + bh; y++)
            {
                for (var x = bx; x < bx + bw; x++)
                {
                    var p = (y * width + x) * 4;
                    var isText = ((y - by) % 14 is >= 4 and <= 10) && x > bx + 10 && x < bx + bw - 12 && ((x / 5 + msg * 7 + y) % 3 == 0);
                    if (isText)
                    {
                        fg[p] = 32;
                        fg[p + 1] = 32;
                        fg[p + 2] = 36;
                    }
                    else if (msg % 3 == 0)
                    {
                        fg[p] = 215;
                        fg[p + 1] = 248;
                        fg[p + 2] = 225;
                    }
                    else
                    {
                        fg[p] = 255;
                        fg[p + 1] = 255;
                        fg[p + 2] = 255;
                    }
                    fg[p + 3] = 255;
                }
            }
            by += bh + 18;
        }

        byte[] RenderTelegramFrame(int scrollY, bool floatingPill)
        {
            var frame = (byte[])wallpaper.Clone();
            for (var y = 0; y < viewHeight; y++)
            {
                var sy = scrollY + y;
                for (var x = 0; x < width; x++)
                {
                    var sp = (sy * width + x) * 4;
                    if (fg[sp + 3] == 255)
                    {
                        var dp = (y * width + x) * 4;
                        frame[dp] = fg[sp];
                        frame[dp + 1] = fg[sp + 1];
                        frame[dp + 2] = fg[sp + 2];
                    }
                }
            }
            if (floatingPill)
            {
                // Semi-opaque floating date badge at y=10..34 center.
                for (var y = 10; y < 34; y++)
                {
                    for (var x = width / 2 - 40; x < width / 2 + 40; x++)
                    {
                        var dp = (y * width + x) * 4;
                        var isLabel = y is >= 17 and <= 26 && x >= width / 2 - 22 && x <= width / 2 + 22;
                        frame[dp] = isLabel ? (byte)255 : (byte)108;
                        frame[dp + 1] = isLabel ? (byte)255 : (byte)138;
                        frame[dp + 2] = isLabel ? (byte)255 : (byte)110;
                    }
                }
            }
            return frame;
        }

        var stitcher = new ScrollCaptureStitcher(width, viewHeight);
        int[] offsets = [0, 120, 255, 395, 515, 640];
        foreach (var scrollY in offsets)
        {
            var frame = RenderTelegramFrame(scrollY, floatingPill: scrollY > 0);
            var res = stitcher.TryAppendFrame(frame);
            var expectedStatus = scrollY == 0 ? ScrollAppendStatus.FirstFrame : ScrollAppendStatus.Stitched;
            AssertEqual(expectedStatus, res.Status, $"Telegram fixed-wallpaper frame at scrollY={scrollY} must stitch without overshoot");
        }

        AssertEqual(docHeight, stitcher.TotalHeight, "Telegram fixed-wallpaper stitched height is exact with zero duplicate bubbles");
    }

    private static void TestAdaptiveWheelScaling()
    {
        var faster = ScrollCaptureStitcher.RecommendNextWheelDelta(-360, measuredDeltaY: 40, activeViewportHeight: 600);
        if (Math.Abs(faster) <= 360)
        {
            throw new InvalidOperationException($"slow app should scale wheel magnitude up, got {faster}");
        }

        var slower = ScrollCaptureStitcher.RecommendNextWheelDelta(-480, measuredDeltaY: 460, activeViewportHeight: 600);
        if (Math.Abs(slower) >= 480)
        {
            throw new InvalidOperationException($"fast app should shrink wheel magnitude down, got {slower}");
        }
    }

    private static byte[] BuildSyntheticDocument(int width, int height)
    {
        var buf = new byte[width * height * 4];
        for (var y = 0; y < height; y++)
        {
            var band = y / 18;
            for (var x = 0; x < width; x++)
            {
                var p = (y * width + x) * 4;
                // Distinct per-row pseudo-text strokes on white background.
                var hash = unchecked((uint)(band * 2654435761u ^ (x / 6) * 2246822519u ^ (y % 18) * 3266489917u));
                var isInk = (y % 18) is >= 4 and <= 13 && x >= 16 && x < width - 32 && (hash % 5 == 0);
                if (isInk)
                {
                    buf[p] = (byte)(30 + (band * 29) % 140);
                    buf[p + 1] = (byte)(30 + (band * 53) % 140);
                    buf[p + 2] = (byte)(30 + (band * 71) % 140);
                }
                else
                {
                    var tint = (byte)(244 + (band % 2) * 11);
                    buf[p] = tint;
                    buf[p + 1] = tint;
                    buf[p + 2] = tint;
                }
                buf[p + 3] = 255;
            }
        }
        return buf;
    }

    private static byte[] BuildTexturedBanner(int width, int height, int seed)
    {
        var buf = new byte[width * height * 4];
        for (var y = 0; y < height; y++)
        {
            for (var x = 0; x < width; x++)
            {
                var p = (y * width + x) * 4;
                var accent = (x / 10 + seed) % 3 == 0 && y is >= 6 and < 20;
                buf[p] = accent ? (byte)45 : (byte)230;
                buf[p + 1] = accent ? (byte)70 : (byte)230;
                buf[p + 2] = accent ? (byte)160 : (byte)235;
                buf[p + 3] = 255;
            }
        }
        return buf;
    }

    private static byte[] ComposeWithStickyChrome(
        int width,
        int viewHeight,
        byte[] header,
        int headerH,
        byte[] footer,
        int footerH,
        byte[] body,
        int bodyScrollY,
        int bodyViewH)
    {
        var stride = width * 4;
        var frame = new byte[viewHeight * stride];
        Buffer.BlockCopy(header, 0, frame, 0, headerH * stride);
        Buffer.BlockCopy(body, bodyScrollY * stride, frame, headerH * stride, bodyViewH * stride);
        Buffer.BlockCopy(footer, 0, frame, (headerH + bodyViewH) * stride, footerH * stride);
        return frame;
    }

    private static byte[] SliceDocument(byte[] doc, int width, int startY, int height)
    {
        var stride = width * 4;
        var frame = new byte[height * stride];
        Buffer.BlockCopy(doc, startY * stride, frame, 0, height * stride);
        return frame;
    }

    private static void PaintScrollbarThumb(byte[] frame, int width, int thumbTop, int thumbHeight)
    {
        for (var y = thumbTop; y < thumbTop + thumbHeight; y++)
        {
            for (var x = width - 14; x < width - 2; x++)
            {
                var p = (y * width + x) * 4;
                frame[p] = 110;
                frame[p + 1] = 110;
                frame[p + 2] = 110;
            }
        }
    }

    private static void AssertEqual<T>(T expected, T actual, string message)
    {
        if (!EqualityComparer<T>.Default.Equals(expected, actual))
        {
            throw new InvalidOperationException($"{message}: expected {expected}, got {actual}");
        }
    }
}
