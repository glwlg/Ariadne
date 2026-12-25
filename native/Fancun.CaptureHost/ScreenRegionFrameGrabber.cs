using System.Diagnostics;
using System.Runtime.InteropServices;

namespace Fancun.CaptureHost;

/// <summary>
/// High-throughput reusable Win32 top-down BGRA32 screen region grabber.
/// Allocates a single DIBSection and memory DC once per recording session to avoid per-frame
/// GDI allocations, optionally draws the real Windows mouse cursor, and renders smooth
/// left/right mouse click ripple highlights directly onto the captured BGRA32 frame.
/// </summary>
internal sealed class ScreenRegionFrameGrabber : IDisposable
{
    private const uint Srccopy = 0x00CC0020;
    private const uint CaptureBlt = 0x40000000;
    private const uint CursorShowing = 0x00000001;
    private const uint DiNormal = 0x0003;
    private const int VkLButton = 0x01;
    private const int VkRButton = 0x02;
    private const double RippleDurationMs = 360.0;

    private readonly PixelRect _region;
    private readonly int _byteLength;
    private readonly List<ActiveRipple> _ripples = new(8);
    private IntPtr _screenDc;
    private IntPtr _memDc;
    private IntPtr _dibBitmap;
    private IntPtr _prevBitmap;
    private IntPtr _dibBits;
    private bool _prevLeftDown;
    private bool _prevRightDown;
    private bool _disposed;

    public int ByteLength => _byteLength;

    private readonly struct ActiveRipple
    {
        public readonly int X;
        public readonly int Y;
        public readonly long StartTicks;
        public readonly bool IsRightClick;

        public ActiveRipple(int x, int y, long startTicks, bool isRightClick)
        {
            X = x;
            Y = y;
            StartTicks = startTicks;
            IsRightClick = isRightClick;
        }
    }

    public ScreenRegionFrameGrabber(PixelRect region)
    {
        _region = region;
        _byteLength = region.Width * region.Height * 4;

        _screenDc = GetDC(IntPtr.Zero);
        if (_screenDc == IntPtr.Zero)
        {
            throw NativeMethods.LastWin32Error("GetDC");
        }
        _memDc = CreateCompatibleDC(_screenDc);
        if (_memDc == IntPtr.Zero)
        {
            Dispose();
            throw NativeMethods.LastWin32Error("CreateCompatibleDC");
        }

        var bmi = new BITMAPINFO
        {
            bmiHeader = new BITMAPINFOHEADER
            {
                biSize = (uint)Marshal.SizeOf<BITMAPINFOHEADER>(),
                biWidth = region.Width,
                biHeight = -region.Height, // Negative height = top-down BGRA32 (matches MF RGB32 & GIF!)
                biPlanes = 1,
                biBitCount = 32,
                biCompression = 0 // BI_RGB
            }
        };

        _dibBitmap = CreateDIBSection(_memDc, ref bmi, 0, out _dibBits, IntPtr.Zero, 0);
        if (_dibBitmap == IntPtr.Zero || _dibBits == IntPtr.Zero)
        {
            Dispose();
            throw NativeMethods.LastWin32Error("CreateDIBSection");
        }
        _prevBitmap = SelectObject(_memDc, _dibBitmap);
        if (_prevBitmap == IntPtr.Zero)
        {
            Dispose();
            throw NativeMethods.LastWin32Error("SelectObject");
        }

        _prevLeftDown = NativeMethods.IsVirtualKeyDown(VkLButton);
        _prevRightDown = NativeMethods.IsVirtualKeyDown(VkRButton);
    }

    public void ResetRipples()
    {
        _ripples.Clear();
        _prevLeftDown = NativeMethods.IsVirtualKeyDown(VkLButton);
        _prevRightDown = NativeMethods.IsVirtualKeyDown(VkRButton);
    }

    public bool CaptureInto(byte[] destination, RegionRecordCursorMode cursorMode)
    {
        if (_disposed || destination.Length < _byteLength)
        {
            return false;
        }
        if (!BitBlt(_memDc, 0, 0, _region.Width, _region.Height, _screenDc, _region.X, _region.Y, Srccopy | CaptureBlt))
        {
            return false;
        }

        var drawCursor = cursorMode != RegionRecordCursorMode.Hidden;
        var drawRipples = cursorMode == RegionRecordCursorMode.CursorAndRipple;

        if (drawCursor)
        {
            DrawCursorOnMemoryDc();
        }
        Marshal.Copy(_dibBits, destination, 0, _byteLength);

        if (drawRipples)
        {
            UpdateAndRenderRipples(destination);
        }
        return true;
    }

    private void UpdateAndRenderRipples(byte[] bgra)
    {
        var nowTicks = Stopwatch.GetTimestamp();
        var leftDown = NativeMethods.IsVirtualKeyDown(VkLButton);
        var rightDown = NativeMethods.IsVirtualKeyDown(VkRButton);

        if ((leftDown && !_prevLeftDown) || (rightDown && !_prevRightDown))
        {
            var pt = NativeMethods.CursorPos();
            var relX = pt.X - _region.X;
            var relY = pt.Y - _region.Y;
            if (relX >= -24 && relY >= -24 && relX < _region.Width + 24 && relY < _region.Height + 24)
            {
                if (leftDown && !_prevLeftDown)
                {
                    _ripples.Add(new ActiveRipple(relX, relY, nowTicks, isRightClick: false));
                }
                if (rightDown && !_prevRightDown)
                {
                    _ripples.Add(new ActiveRipple(relX, relY, nowTicks, isRightClick: true));
                }
                while (_ripples.Count > 12)
                {
                    _ripples.RemoveAt(0);
                }
            }
        }
        _prevLeftDown = leftDown;
        _prevRightDown = rightDown;

        if (_ripples.Count == 0) return;

        var ticksToMs = 1000.0 / Stopwatch.Frequency;
        for (var i = _ripples.Count - 1; i >= 0; i--)
        {
            var r = _ripples[i];
            var elapsedMs = (nowTicks - r.StartTicks) * ticksToMs;
            var progress = elapsedMs / RippleDurationMs;
            if (progress < 0 || progress >= 1.0)
            {
                _ripples.RemoveAt(i);
                continue;
            }
            ClickRippleRenderer.DrawRingBgra(bgra, _region.Width, _region.Height, r.X, r.Y, progress, r.IsRightClick);
        }
    }

    private void DrawCursorOnMemoryDc()
    {
        var cursorInfo = new CURSORINFO { cbSize = Marshal.SizeOf<CURSORINFO>() };
        if (!GetCursorInfo(ref cursorInfo) || (cursorInfo.flags & CursorShowing) == 0 || cursorInfo.hCursor == IntPtr.Zero)
        {
            return;
        }

        var drawX = cursorInfo.ptScreenPos.X - _region.X;
        var drawY = cursorInfo.ptScreenPos.Y - _region.Y;
        var iconCopy = CopyIcon(cursorInfo.hCursor);
        var hIcon = iconCopy != IntPtr.Zero ? iconCopy : cursorInfo.hCursor;
        try
        {
            if (GetIconInfo(hIcon, out var iconInfo))
            {
                try
                {
                    drawX -= iconInfo.xHotspot;
                    drawY -= iconInfo.yHotspot;
                }
                finally
                {
                    if (iconInfo.hbmColor != IntPtr.Zero) DeleteObject(iconInfo.hbmColor);
                    if (iconInfo.hbmMask != IntPtr.Zero) DeleteObject(iconInfo.hbmMask);
                }
            }

            if (drawX >= -64 && drawY >= -64 && drawX < _region.Width + 64 && drawY < _region.Height + 64)
            {
                _ = DrawIconEx(_memDc, drawX, drawY, hIcon, 0, 0, 0, IntPtr.Zero, DiNormal);
            }
        }
        finally
        {
            if (iconCopy != IntPtr.Zero)
            {
                _ = DestroyIcon(iconCopy);
            }
        }
    }

    public void Dispose()
    {
        if (_disposed) return;
        _disposed = true;
        if (_prevBitmap != IntPtr.Zero && _memDc != IntPtr.Zero)
        {
            _ = SelectObject(_memDc, _prevBitmap);
            _prevBitmap = IntPtr.Zero;
        }
        if (_dibBitmap != IntPtr.Zero)
        {
            _ = DeleteObject(_dibBitmap);
            _dibBitmap = IntPtr.Zero;
        }
        if (_memDc != IntPtr.Zero)
        {
            _ = DeleteDC(_memDc);
            _memDc = IntPtr.Zero;
        }
        if (_screenDc != IntPtr.Zero)
        {
            _ = ReleaseDC(IntPtr.Zero, _screenDc);
            _screenDc = IntPtr.Zero;
        }
        _dibBits = IntPtr.Zero;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct BITMAPINFOHEADER
    {
        public uint biSize;
        public int biWidth;
        public int biHeight;
        public ushort biPlanes;
        public ushort biBitCount;
        public uint biCompression;
        public uint biSizeImage;
        public int biXPelsPerMeter;
        public int biYPelsPerMeter;
        public uint biClrUsed;
        public uint biClrImportant;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct BITMAPINFO
    {
        public BITMAPINFOHEADER bmiHeader;
        public uint bmiColors;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct CURSORINFO
    {
        public int cbSize;
        public uint flags;
        public IntPtr hCursor;
        public NativeMethods.POINT ptScreenPos;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct ICONINFO
    {
        [MarshalAs(UnmanagedType.Bool)]
        public bool fIcon;
        public int xHotspot;
        public int yHotspot;
        public IntPtr hbmMask;
        public IntPtr hbmColor;
    }

    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr GetDC(IntPtr hwnd);

    [DllImport("user32.dll")]
    private static extern int ReleaseDC(IntPtr hwnd, IntPtr hdc);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr CreateCompatibleDC(IntPtr hdc);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr CreateDIBSection(IntPtr hdc, ref BITMAPINFO pbmi, uint iUsage, out IntPtr ppvBits, IntPtr hSection, uint dwOffset);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr SelectObject(IntPtr hdc, IntPtr hObject);

    [DllImport("gdi32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BitBlt(IntPtr hdc, int x, int y, int cx, int cy, IntPtr hdcSrc, int x1, int y1, uint rop);

    [DllImport("gdi32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DeleteObject(IntPtr hObject);

    [DllImport("gdi32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DeleteDC(IntPtr hdc);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetCursorInfo(ref CURSORINFO pci);

    [DllImport("user32.dll")]
    private static extern IntPtr CopyIcon(IntPtr hIcon);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DestroyIcon(IntPtr hIcon);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetIconInfo(IntPtr hIcon, out ICONINFO piconinfo);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DrawIconEx(IntPtr hdc, int xLeft, int yTop, IntPtr hIcon, int cxWidth, int cyWidth, uint istepIfAniCur, IntPtr hbrFlickerFreeDraw, uint diFlags);
}
