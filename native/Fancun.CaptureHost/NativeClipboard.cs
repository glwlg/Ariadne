using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Media;
using System.Windows.Media.Imaging;

namespace Fancun.CaptureHost;

internal static class NativeClipboard
{
    private const uint CfDib = 8;
    private const uint GmemMoveable = 0x0002;
    private const int BitmapInfoHeaderSize = 40;
    private const short Planes = 1;
    private const short BitsPerPixel = 32;
    private const int BiRgb = 0;

    public static void WriteTextWithRetry(string text)
    {
        Exception? lastError = null;
        for (var attempt = 0; attempt < 12; attempt++)
        {
            try
            {
                Clipboard.SetText(text);
                return;
            }
            catch (Exception ex)
            {
                lastError = ex;
                Thread.Sleep(15 + attempt * 10);
            }
        }
        throw new InvalidOperationException(lastError?.Message ?? "剪贴板不可用", lastError);
    }

    public static void WritePngWithRetry(byte[] png)
    {
        var dib = PngToDib(png);
        Exception? lastError = null;
        for (var attempt = 0; attempt < 12; attempt++)
        {
            try
            {
                WriteImageOnce(dib, png);
                return;
            }
            catch (Exception ex)
            {
                lastError = ex;
                Thread.Sleep(15 + attempt * 10);
            }
        }
        throw new InvalidOperationException(lastError?.Message ?? "剪贴板不可用", lastError);
    }

    private static byte[] PngToDib(byte[] png)
    {
        var source = DecodePng(png);
        BitmapSource bitmap = source.Format == PixelFormats.Bgra32
            ? source
            : new FormatConvertedBitmap(source, PixelFormats.Bgra32, null, 0);
        bitmap.Freeze();

        var width = bitmap.PixelWidth;
        var height = bitmap.PixelHeight;
        if (width <= 0 || height <= 0)
        {
            throw new InvalidOperationException("剪贴板图片尺寸无效");
        }

        var stride = checked(width * 4);
        var pixels = new byte[checked(stride * height)];
        bitmap.CopyPixels(pixels, stride, 0);

        var dib = new byte[checked(BitmapInfoHeaderSize + pixels.Length)];
        WriteInt32(dib, 0, BitmapInfoHeaderSize);
        WriteInt32(dib, 4, width);
        WriteInt32(dib, 8, height);
        WriteInt16(dib, 12, Planes);
        WriteInt16(dib, 14, BitsPerPixel);
        WriteInt32(dib, 16, BiRgb);
        WriteInt32(dib, 20, pixels.Length);

        var targetOffset = BitmapInfoHeaderSize;
        for (var y = height - 1; y >= 0; y--)
        {
            Buffer.BlockCopy(pixels, y * stride, dib, targetOffset, stride);
            targetOffset += stride;
        }
        return dib;
    }

    private static BitmapSource DecodePng(byte[] png)
    {
        using var stream = new MemoryStream(png);
        var image = new BitmapImage();
        image.BeginInit();
        image.CacheOption = BitmapCacheOption.OnLoad;
        image.StreamSource = stream;
        image.EndInit();
        image.Freeze();
        return image;
    }

    private static void WriteImageOnce(byte[] dib, byte[] png)
    {
        if (!OpenClipboard(IntPtr.Zero))
        {
            throw NativeMethods.LastWin32Error("OpenClipboard");
        }

        try
        {
            if (!EmptyClipboard())
            {
                throw NativeMethods.LastWin32Error("EmptyClipboard");
            }

            // Provide compressed PNG bytes alongside CF_DIB so Chromium/Electron clients paste without re-encoding raw DIB.
            var pngFormat = RegisterClipboardFormatW("PNG");
            if (pngFormat != 0 && png.Length > 0)
            {
                SetClipboardBytes(pngFormat, png);
            }

            SetClipboardBytes(CfDib, dib);

            if (!IsClipboardFormatAvailable(CfDib))
            {
                throw new InvalidOperationException("剪贴板未接受图片");
            }
        }
        finally
        {
            CloseClipboard();
        }
    }

    private static void SetClipboardBytes(uint format, byte[] data)
    {
        var handle = GlobalAlloc(GmemMoveable, new UIntPtr((uint)data.Length));
        if (handle == IntPtr.Zero)
        {
            throw NativeMethods.LastWin32Error("GlobalAlloc");
        }
        try
        {
            var pointer = GlobalLock(handle);
            if (pointer == IntPtr.Zero)
            {
                throw NativeMethods.LastWin32Error("GlobalLock");
            }
            try
            {
                Marshal.Copy(data, 0, pointer, data.Length);
            }
            finally
            {
                GlobalUnlock(handle);
            }

            if (SetClipboardData(format, handle) == IntPtr.Zero)
            {
                throw NativeMethods.LastWin32Error("SetClipboardData");
            }
            handle = IntPtr.Zero;
        }
        finally
        {
            if (handle != IntPtr.Zero)
            {
                GlobalFree(handle);
            }
        }
    }

    private static void WriteInt16(byte[] data, int offset, short value)
    {
        var bytes = BitConverter.GetBytes(value);
        Buffer.BlockCopy(bytes, 0, data, offset, bytes.Length);
    }

    private static void WriteInt32(byte[] data, int offset, int value)
    {
        var bytes = BitConverter.GetBytes(value);
        Buffer.BlockCopy(bytes, 0, data, offset, bytes.Length);
    }

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool OpenClipboard(IntPtr hwnd);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool CloseClipboard();

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EmptyClipboard();

    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr SetClipboardData(uint format, IntPtr handle);

    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    private static extern uint RegisterClipboardFormatW(string format);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsClipboardFormatAvailable(uint format);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr GlobalAlloc(uint flags, UIntPtr bytes);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr GlobalLock(IntPtr handle);

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GlobalUnlock(IntPtr handle);

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern IntPtr GlobalFree(IntPtr handle);
}
