namespace Fancun.CaptureHost;

internal static class Program
{
    public static void Main()
    {
        var root = Path.Combine(Path.GetTempPath(), "fancun-color-format-tests-" + Guid.NewGuid().ToString("N"));
        var path = Path.Combine(root, "nested", "capture-color-format.txt");
        try
        {
            AssertEqual(ColorFormat.Rgb, ColorFormatPreferences.Load(path), "missing preference defaults to RGB");

            ColorFormatPreferences.Save(path, ColorFormat.Hex);
            AssertEqual(ColorFormat.Hex, ColorFormatPreferences.Load(path), "saved HEX preference is reloaded");

            ColorFormatPreferences.Save(path, ColorFormat.Rgb);
            AssertEqual(ColorFormat.Rgb, ColorFormatPreferences.Load(path), "saved RGB preference replaces HEX");

            File.WriteAllText(path, "unknown");
            AssertEqual(ColorFormat.Rgb, ColorFormatPreferences.Load(path), "invalid preference defaults to RGB");

            AssertEqual(
                ColorPickerShortcutAction.ToggleFormat,
                ColorPickerShortcutResolver.Resolve(isShiftKey: true, isCKey: false, controlDown: false, isRepeat: false),
                "initial Shift keydown toggles the color format");
            AssertEqual(
                ColorPickerShortcutAction.Consume,
                ColorPickerShortcutResolver.Resolve(isShiftKey: true, isCKey: false, controlDown: false, isRepeat: true),
                "repeated Shift keydown does not toggle again");
            AssertEqual(
                ColorPickerShortcutAction.CopyColor,
                ColorPickerShortcutResolver.Resolve(isShiftKey: false, isCKey: true, controlDown: false, isRepeat: false),
                "C still copies after a Shift event");
            AssertEqual(
                ColorPickerShortcutAction.None,
                ColorPickerShortcutResolver.Resolve(isShiftKey: false, isCKey: true, controlDown: true, isRepeat: false),
                "Ctrl+C is not consumed by the color picker");

            var monitors = new (int X, int Y, int Width, int Height)[]
            {
                (0, 0, 1920, 1080),
                (1920, 0, 2560, 1440)
            };
            AssertEqual(
                1,
                OverlayFocusTargetResolver.SelectTargetIndex(monitors, cursorX: 2200, cursorY: 400),
                "selects the overlay monitor containing the cursor");
            AssertEqual(
                0,
                OverlayFocusTargetResolver.SelectTargetIndex(monitors, cursorX: -50, cursorY: 200),
                "falls back to nearest monitor when cursor is outside bounds");
            AssertEqual(
                -1,
                OverlayFocusTargetResolver.SelectTargetIndex(Array.Empty<(int X, int Y, int Width, int Height)>(), cursorX: 0, cursorY: 0),
                "returns -1 when no monitors exist");

            AssertEqual(
                true,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: false,
                    hasActiveTextEditor: false,
                    isWindowForeground: false,
                    isWindowActive: true,
                    isOverlayKeyboardFocused: true,
                    attempt: 0,
                    maxAttempts: 8),
                "retries initial focus when another window such as network mini still holds foreground");
            AssertEqual(
                true,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: false,
                    hasActiveTextEditor: false,
                    isWindowForeground: true,
                    isWindowActive: true,
                    isOverlayKeyboardFocused: false,
                    attempt: 2,
                    maxAttempts: 8),
                "retries initial focus when overlay canvas does not yet own keyboard focus");
            AssertEqual(
                false,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: false,
                    hasActiveTextEditor: false,
                    isWindowForeground: true,
                    isWindowActive: true,
                    isOverlayKeyboardFocused: true,
                    attempt: 2,
                    maxAttempts: 8),
                "stops retrying once overlay window is foreground, active, and keyboard-focused");
            AssertEqual(
                false,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: false,
                    hasActiveTextEditor: true,
                    isWindowForeground: false,
                    isWindowActive: false,
                    isOverlayKeyboardFocused: false,
                    attempt: 0,
                    maxAttempts: 8),
                "does not steal focus back from the text annotation editor");
            AssertEqual(
                false,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: true,
                    hasActiveTextEditor: false,
                    isWindowForeground: false,
                    isWindowActive: false,
                    isOverlayKeyboardFocused: false,
                    attempt: 0,
                    maxAttempts: 8),
                "does not keep focusing after capture is completed");
            AssertEqual(
                false,
                OverlayFocusTargetResolver.ShouldRetryInitialFocus(
                    completed: false,
                    hasActiveTextEditor: false,
                    isWindowForeground: false,
                    isWindowActive: false,
                    isOverlayKeyboardFocused: false,
                    attempt: 8,
                    maxAttempts: 8),
                "stops the initial focus retry after the attempt budget");
            AssertEqual(
                true,
                OverlayFocusTargetResolver.ShouldRefocusOverlayOnPointerMove(
                    completed: false,
                    hasActiveTextEditor: false,
                    isWindowActive: false,
                    isOverlayKeyboardFocusWithin: false),
                "pointer move refocuses inactive overlay without requiring a click");
            AssertEqual(
                false,
                OverlayFocusTargetResolver.ShouldRefocusOverlayOnPointerMove(
                    completed: false,
                    hasActiveTextEditor: true,
                    isWindowActive: true,
                    isOverlayKeyboardFocusWithin: true),
                "pointer move does not steal focus from active text annotation editor");
            AssertEqual(true, OverlayFocusTargetResolver.ShouldRestorePreCaptureForeground("pin"), "pin restores pre-capture foreground window");
            AssertEqual(true, OverlayFocusTargetResolver.ShouldRestorePreCaptureForeground("copy"), "copy restores pre-capture foreground window");
            AssertEqual(true, OverlayFocusTargetResolver.ShouldRestorePreCaptureForeground(""), "cancel restores pre-capture foreground window");
            AssertEqual(false, OverlayFocusTargetResolver.ShouldRestorePreCaptureForeground("record"), "record keeps focus for recording session");
            AssertEqual(false, OverlayFocusTargetResolver.ShouldRestorePreCaptureForeground("scroll"), "scroll keeps focus for scroll session");

            AssertEqual(
                OverlayClipboardMode.DirectNativeWrite,
                CaptureClipboardPolicy.ResolveMode("copy", autoCopy: false, directClipboardCopy: true),
                "plain copy writes clipboard natively before closing overlay");
            AssertEqual(
                OverlayClipboardMode.RedactCopyCallback,
                CaptureClipboardPolicy.ResolveMode("copy", autoCopy: false, directClipboardCopy: false),
                "auto-redacted copy waits for redact-copy callback before closing overlay");
            AssertEqual(
                OverlayClipboardMode.RedactCopyCallback,
                CaptureClipboardPolicy.ResolveMode("redact_copy", autoCopy: false, directClipboardCopy: true),
                "explicit redact_copy always uses redact-copy callback");
            AssertEqual(
                OverlayClipboardMode.DirectNativeWrite,
                CaptureClipboardPolicy.ResolveMode("pin", autoCopy: true, directClipboardCopy: true),
                "pin with autoCopy writes clipboard before closing overlay");
            AssertEqual(
                OverlayClipboardMode.RedactCopyCallback,
                CaptureClipboardPolicy.ResolveMode("save_as", autoCopy: true, directClipboardCopy: false),
                "save_as with autoCopy and autoRedact waits for redact-copy callback before closing overlay");
            AssertEqual(
                OverlayClipboardMode.None,
                CaptureClipboardPolicy.ResolveMode("pin", autoCopy: false, directClipboardCopy: true),
                "pin without autoCopy skips clipboard write");

            AssertEqual(90, CaptureImagePolicy.NormalizeQuality(0), "unset quality defaults to 90");
            AssertEqual(100, CaptureImagePolicy.NormalizeQuality(120), "quality above 100 clamps to 100");
            AssertEqual(false, CaptureImagePolicy.ShouldCompressForSize(100), "quality 100 disables size-capped downscaling");
            AssertEqual(true, CaptureImagePolicy.ShouldCompressForSize(90), "default quality enables size-capped downscaling");
            AssertEqual(
                0,
                CaptureImagePolicy.NextMaxLongEdge(3840, 2160, CaptureImagePolicy.TargetMaxPngBytes, 90),
                "PNG within 2 MiB budget stays at native resolution");
            AssertEqual(
                2048,
                CaptureImagePolicy.NextMaxLongEdge(3840, 2160, CaptureImagePolicy.TargetMaxPngBytes + 1, 90),
                "oversized 4K PNG first steps down to 2048px long edge");
            AssertEqual(
                1600,
                CaptureImagePolicy.NextMaxLongEdge(2048, 1152, CaptureImagePolicy.TargetMaxPngBytes + 1, 90),
                "still-oversized 2048px PNG steps down to 1600px");
            AssertEqual(
                0,
                CaptureImagePolicy.NextMaxLongEdge(1280, 720, CaptureImagePolicy.TargetMaxPngBytes + 1, 90),
                "PNG compression stops at 1280px floor to preserve text readability");
            AssertEqual(
                (2048, 1152),
                CaptureImagePolicy.FitLongEdge(3840, 2160, 2048),
                "4K 16:9 fits cleanly into 2048x1152");
            AssertEqual(
                false,
                CaptureImagePolicy.ShouldCompressOverlayPng("save_as", "shot.jpg", OverlayClipboardMode.None, 90),
                "JPEG-only save_as skips PNG downscale so Go encodes JPEG from crisp source");
            AssertEqual(
                false,
                CaptureImagePolicy.ShouldCompressOverlayPng("qr", "", OverlayClipboardMode.None, 90),
                "QR action skips size-capped downscaling");

            // UI-like BGR24 image with crisp blocks quantizes cleanly above PSNR threshold.
            var uiW = 64;
            var uiH = 32;
            var uiStride = uiW * 3;
            var uiPixels = new byte[uiStride * uiH];
            for (var y = 0; y < uiH; y++)
            {
                for (var x = 0; x < uiW; x++)
                {
                    var p = y * uiStride + x * 3;
                    byte c = (x % 8 < 2 && y % 6 < 3) ? (byte)24 : (byte)255;
                    uiPixels[p] = c;
                    uiPixels[p + 1] = c;
                    uiPixels[p + 2] = c;
                }
            }
            var quantizedOk = CaptureImagePolicy.TryQuantizeBgr24ToIndexed8(uiPixels, uiW, uiH, uiStride, out var uiIndices, out var uiPal, out var uiPsnr);
            AssertEqual(true, quantizedOk, "UI screenshot quantizes cleanly to PNG-8");
            AssertEqual(uiW * uiH, uiIndices.Length, "quantized index buffer matches pixel count");
            AssertEqual(true, uiPal.Length >= 6 && uiPsnr >= 50.0, "UI screenshot preserves crisp fidelity");

            // Full smooth RGB rainbow triggers PSNR guard so photos do not band.
            var photoW = 128;
            var photoH = 128;
            var photoStride = photoW * 3;
            var photoPixels = new byte[photoStride * photoH];
            for (var y = 0; y < photoH; y++)
            {
                for (var x = 0; x < photoW; x++)
                {
                    var p = y * photoStride + x * 3;
                    photoPixels[p] = (byte)(128 + 120 * Math.Sin(x / 6.0) * Math.Cos(y / 6.0));
                    photoPixels[p + 1] = (byte)(y * 2);
                    photoPixels[p + 2] = (byte)(x * 2);
                }
            }
            var photoOk = CaptureImagePolicy.TryQuantizeBgr24ToIndexed8(photoPixels, photoW, photoH, photoStride, out _, out _, out var photoPsnr);
            AssertEqual(false, photoOk, $"smooth rainbow photo rejects PNG-8 banding (psnr={photoPsnr:F1})");

            NetworkMiniTests.Run();
            LivePinTests.Run();
            RegionRecordTests.Run();
            ScrollCaptureTests.Run();
            WindowSnapTests.Run();
            Console.WriteLine("Capture, live PiP, region record, scroll capture, window snap, and native network mini tests passed.");
        }
        finally
        {
            if (Directory.Exists(root))
            {
                Directory.Delete(root, true);
            }
        }
    }

    private static void AssertEqual<T>(T expected, T actual, string behavior)
    {
        if (!EqualityComparer<T>.Default.Equals(expected, actual))
        {
            throw new InvalidOperationException($"{behavior}: expected {expected}, got {actual}");
        }
    }
}
