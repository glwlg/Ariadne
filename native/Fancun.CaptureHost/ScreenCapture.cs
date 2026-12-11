using System.IO;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;

namespace Fancun.CaptureHost;

internal sealed class ScreenCapture : IDisposable
{
    private readonly BitmapSource _pixelSource;
    private readonly byte[] _sampleBuffer;
    private readonly int _sampleStride;

    private ScreenCapture(Int32Rect bounds, BitmapSource source, double scaleX, double scaleY)
    {
        Bounds = bounds;
        Source = source;
        (_pixelSource, _sampleStride) = PreparePixelSource(source);
        _sampleBuffer = new byte[_sampleStride];
        ScaleX = scaleX;
        ScaleY = scaleY;
    }

    public BitmapSource Source { get; }
    public double ScaleX { get; }
    public double ScaleY { get; }
    public Int32Rect Bounds { get; }
    public double DipWidth => Bounds.Width / ScaleX;
    public double DipHeight => Bounds.Height / ScaleY;

    public static IReadOnlyList<ScreenCapture> CaptureAll()
    {
        var captures = new List<ScreenCapture>();
        foreach (var target in NativeMethods.MonitorTargets())
        {
            captures.Add(Capture(target.Bounds, target.ScaleX, target.ScaleY));
        }
        return captures;
    }

    public byte[] CropPng(Int32Rect physicalRect)
    {
        return EncodePng(CropSource(physicalRect), compressForSize: false).Png;
    }

    public static (byte[] Png, int Width, int Height) EncodePng(
        BitmapSource source,
        int quality = CaptureImagePolicy.DefaultQuality,
        bool compressForSize = true)
    {
        BitmapSource opaque = source.Format == PixelFormats.Bgr24
            ? source
            : new FormatConvertedBitmap(source, PixelFormats.Bgr24, null, 0);
        if (!opaque.IsFrozen)
        {
            opaque.Freeze();
        }

        var allowOptimize = compressForSize && CaptureImagePolicy.ShouldCompressForSize(quality);
        var png = EncodeBestPngForOpaque(opaque, allowOptimize);
        var currentWidth = opaque.PixelWidth;
        var currentHeight = opaque.PixelHeight;
        if (!allowOptimize)
        {
            return (png, currentWidth, currentHeight);
        }

        // ponytail: WIC PngBitmapEncoder uses default deflate; Go recompresses history/files with BestCompression.
        while (true)
        {
            var nextEdge = CaptureImagePolicy.NextMaxLongEdge(currentWidth, currentHeight, png.Length, quality);
            if (nextEdge <= 0)
            {
                break;
            }
            var (targetWidth, targetHeight) = CaptureImagePolicy.FitLongEdge(opaque.PixelWidth, opaque.PixelHeight, nextEdge);
            if (targetWidth >= currentWidth && targetHeight >= currentHeight)
            {
                break;
            }
            var scaled = new TransformedBitmap(
                opaque,
                new ScaleTransform(
                    (double)targetWidth / opaque.PixelWidth,
                    (double)targetHeight / opaque.PixelHeight));
            scaled.Freeze();
            BitmapSource scaledOpaque = scaled.Format == PixelFormats.Bgr24
                ? scaled
                : new FormatConvertedBitmap(scaled, PixelFormats.Bgr24, null, 0);
            if (!scaledOpaque.IsFrozen)
            {
                scaledOpaque.Freeze();
            }
            png = EncodeBestPngForOpaque(scaledOpaque, allowQuantize: true);
            currentWidth = scaledOpaque.PixelWidth;
            currentHeight = scaledOpaque.PixelHeight;
        }

        return (png, currentWidth, currentHeight);
    }

    private static byte[] EncodeBestPngForOpaque(BitmapSource opaque, bool allowQuantize)
    {
        var width = opaque.PixelWidth;
        var height = opaque.PixelHeight;
        if (allowQuantize && (long)width * height >= 65536)
        {
            var png8 = TryEncodeQuantizedPng8(opaque);
            if (png8 != null)
            {
                return png8;
            }
            return EncodePngRaw(opaque);
        }

        var png24 = EncodePngRaw(opaque);
        if (!allowQuantize || png24.Length < CaptureImagePolicy.MinQuantizePngBytes)
        {
            return png24;
        }
        var smallPng8 = TryEncodeQuantizedPng8(opaque);
        return smallPng8 != null && smallPng8.Length < png24.Length ? smallPng8 : png24;
    }

    private static byte[]? TryEncodeQuantizedPng8(BitmapSource opaque)
    {
        var width = opaque.PixelWidth;
        var height = opaque.PixelHeight;
        var stride = (width * 3 + 3) & ~3;
        var pixels = new byte[checked(stride * height)];
        opaque.CopyPixels(pixels, stride, 0);
        if (!CaptureImagePolicy.TryQuantizeBgr24ToIndexed8(pixels, width, height, stride, out var indices, out var paletteRgb, out _))
        {
            return null;
        }
        var palCount = paletteRgb.Length / 3;
        var colors = new Color[palCount];
        for (var i = 0; i < palCount; i++)
        {
            colors[i] = Color.FromRgb(paletteRgb[i * 3], paletteRgb[i * 3 + 1], paletteRgb[i * 3 + 2]);
        }
        var indexed = BitmapSource.Create(width, height, 96, 96, PixelFormats.Indexed8, new BitmapPalette(colors), indices, width);
        indexed.Freeze();
        return EncodePngRaw(indexed);
    }

    private static byte[] EncodePngRaw(BitmapSource source)
    {
        var encoder = new PngBitmapEncoder();
        encoder.Frames.Add(BitmapFrame.Create(source));
        using var stream = new MemoryStream();
        encoder.Save(stream);
        return stream.ToArray();
    }

    public BitmapSource CropSource(Int32Rect physicalRect)
    {
        var rect = ClampRect(physicalRect);
        var crop = new CroppedBitmap(Source, rect);
        crop.Freeze();
        return crop;
    }

    public Color SamplePixel(int physicalX, int physicalY)
    {
        var x = Math.Clamp(physicalX, 0, _pixelSource.PixelWidth - 1);
        var y = Math.Clamp(physicalY, 0, _pixelSource.PixelHeight - 1);
        _pixelSource.CopyPixels(new Int32Rect(x, y, 1, 1), _sampleBuffer, _sampleStride, 0);
        return Color.FromRgb(_sampleBuffer[2], _sampleBuffer[1], _sampleBuffer[0]);
    }

    public void Dispose()
    {
    }

    private Int32Rect ClampRect(Int32Rect physicalRect)
    {
        var x = Math.Clamp(physicalRect.X, 0, Source.PixelWidth - 1);
        var y = Math.Clamp(physicalRect.Y, 0, Source.PixelHeight - 1);
        var width = Math.Clamp(physicalRect.Width, 1, Source.PixelWidth - x);
        var height = Math.Clamp(physicalRect.Height, 1, Source.PixelHeight - y);
        return new Int32Rect(x, y, width, height);
    }

    private static (BitmapSource Source, int Stride) PreparePixelSource(BitmapSource source)
    {
        if (source.Format == PixelFormats.Bgra32 || source.Format == PixelFormats.Bgr32 || source.Format == PixelFormats.Pbgra32)
        {
            return (source, 4);
        }

        var converted = new FormatConvertedBitmap(source, PixelFormats.Bgra32, null, 0);
        converted.Freeze();
        return (converted, 4);
    }

    private static ScreenCapture Capture(Int32Rect bounds, double scaleX, double scaleY)
    {
        var source = NativeMethods.CaptureRegion(bounds);
        if (scaleX <= 0)
        {
            scaleX = 1.0;
        }
        if (scaleY <= 0)
        {
            scaleY = 1.0;
        }
        return new ScreenCapture(bounds, source, scaleX, scaleY);
    }
}
