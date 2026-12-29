using System.ComponentModel;
using System.Runtime.InteropServices;
using System.Text;
using System.Windows;
using System.Windows.Interop;
using System.Windows.Media.Imaging;

namespace Fancun.CaptureHost;

internal static partial class NativeMethods
{
    public const int HtCaption = 0x0002;
    public const uint SwpNoSize = 0x0001;
    public const uint SwpNoMove = 0x0002;
    public const int SwpNoZOrder = 0x0004;
    public const uint SwpNoActivate = 0x0010;
    public const uint SwpFrameChanged = 0x0020;
    public const int SwpShowWindow = 0x0040;
    public const uint SwpAsyncWindowPos = 0x4000;
    private const int SwHide = 0;
    private const int SwShowMaximized = 3;
    private const int SwShowNoActivate = 4;
    private const int SwShow = 5;
    private const int SwRestore = 9;
    public const uint WsPopup = 0x80000000u;
    public const uint WsVisible = 0x10000000u;
    public const uint CsDblClks = 0x0008u;
    private const int IdcArrow = 32512;
    private const int GwlExStyle = -20;
    public const long WsExTransparent = 0x00000020L;
    public const long WsExToolWindow = 0x00000080L;
    public const long WsExAppWindow = 0x00040000L;
    public const long WsExLayered = 0x00080000L;
    public const long WsExNoActivate = 0x08000000L;
    private const uint LwaAlpha = 0x00000002;
    private const uint WdaExcludeFromCapture = 0x00000011;
    private const int DwmwaExtendedFrameBounds = 9;
    private const int DwmwaCloaked = 14;
    private const int DwmwaWindowCornerPreference = 33;
    private const int DwmwaBorderColor = 34;
    private const int DwmwcpRound = 2;
    public const uint DwmTnpRectDestination = 0x00000001;
    public const uint DwmTnpRectSource = 0x00000002;
    public const uint DwmTnpOpacity = 0x00000004;
    public const uint DwmTnpVisible = 0x00000008;
    public const uint DwmTnpSourceClientAreaOnly = 0x00000010;
    public static readonly IntPtr HwndTopMost = new(-1);
    public static readonly IntPtr HwndBottom = new(1);
    public const int WmNcLButtonDown = 0x00A1;
    public const int WmHotkey = 0x0312;
    public const uint VkF9 = 0x78;
    public const uint VkF10 = 0x79;
    public const int VkEscape = 0x1B;
    public const int VkReturn = 0x0D;
    public const int VkSpace = 0x20;
    public const int VkRightButton = 0x02;
    public const ushort VkPageDown = 0x22;
    public const ushort VkDown = 0x28;
    private const uint InputMouse = 0;
    private const uint InputKeyboard = 1;
    private const uint MouseEventfWheel = 0x0800;
    private const uint KeyEventfKeyUp = 0x0002;
    private const uint GaRoot = 2;
    private const int LogPixelsX = 88;
    private const int LogPixelsY = 90;
    private const uint Srccopy = 0x00CC0020;
    private const uint CaptureBlt = 0x40000000;

    private static readonly IntPtr DpiAwarenessContextPerMonitorAwareV2 = new(-4);

    public static void EnablePerMonitorDpiAwareness()
    {
        try
        {
            SetProcessDpiAwarenessContext(DpiAwarenessContextPerMonitorAwareV2);
        }
        catch
        {
            // Older Windows builds still run correctly with the manifest DPI setting.
        }
    }

    public static POINT CursorPos()
    {
        if (GetCursorPos(out var point))
        {
            return point;
        }
        return new POINT { X = 80, Y = 80 };
    }

    public static bool MoveCursor(int x, int y)
    {
        return SetCursorPos(x, y);
    }

    public static IntPtr RootWindowAtPoint(int x, int y)
    {
        var child = WindowFromPoint(new POINT { X = x, Y = y });
        if (child == IntPtr.Zero)
        {
            return IntPtr.Zero;
        }
        var root = GetAncestor(child, GaRoot);
        return root != IntPtr.Zero ? root : child;
    }

    public static bool SendMouseWheel(int wheelDelta)
    {
        var input = new INPUT
        {
            type = InputMouse,
            u = new INPUTUNION
            {
                mi = new MOUSEINPUT
                {
                    dwFlags = MouseEventfWheel,
                    mouseData = unchecked((uint)wheelDelta)
                }
            }
        };
        return SendInput(1, [input], Marshal.SizeOf<INPUT>()) == 1;
    }

    public static bool SendKeyTap(ushort virtualKey)
    {
        INPUT[] inputs =
        [
            new INPUT
            {
                type = InputKeyboard,
                u = new INPUTUNION
                {
                    ki = new KEYBDINPUT { wVk = virtualKey }
                }
            },
            new INPUT
            {
                type = InputKeyboard,
                u = new INPUTUNION
                {
                    ki = new KEYBDINPUT { wVk = virtualKey, dwFlags = KeyEventfKeyUp }
                }
            }
        ];
        return SendInput((uint)inputs.Length, inputs, Marshal.SizeOf<INPUT>()) == inputs.Length;
    }

    public static void PlaceWindowInPhysicalPixels(System.Windows.Window window, int x, int y, int width, int height)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        SetWindowPos(hwnd, IntPtr.Zero, x, y, Math.Max(1, width), Math.Max(1, height), SwpNoZOrder | SwpShowWindow);
    }

    public static void PlaceWindowInPhysicalPixelsNoActivate(System.Windows.Window window, int x, int y, int width, int height)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        SetWindowPos(hwnd, IntPtr.Zero, x, y, Math.Max(1, width), Math.Max(1, height), (uint)SwpNoZOrder | SwpNoActivate);
    }

    public static void PlaceHwndInPhysicalPixels(IntPtr hwnd, int x, int y, int width, int height)
    {
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        SetWindowPos(hwnd, IntPtr.Zero, x, y, Math.Max(1, width), Math.Max(1, height), (uint)SwpNoZOrder | SwpNoActivate);
    }

    public static void ActivateOverlayWindow(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var foreground = GetForegroundWindow();
        var foregroundThread = foreground == IntPtr.Zero ? 0u : GetWindowThreadProcessId(foreground, out _);
        var targetThread = GetWindowThreadProcessId(hwnd, out _);
        var attached = false;
        try
        {
            if (foregroundThread != 0 && foregroundThread != targetThread)
            {
                attached = AttachThreadInput(foregroundThread, targetThread, true);
            }
            ShowWindow(hwnd, SwShow);
            BringWindowToTop(hwnd);
            SetForegroundWindow(hwnd);
            SetActiveWindow(hwnd);
            SetFocus(hwnd);
        }
        finally
        {
            if (attached)
            {
                AttachThreadInput(foregroundThread, targetThread, false);
            }
        }
    }

    public static bool IsForegroundWindow(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        return hwnd != IntPtr.Zero && GetForegroundWindow() == hwnd;
    }

    public static Int32Rect WindowRect(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero || !GetWindowRect(hwnd, out var rect))
        {
            return new Int32Rect(0, 0, 1, 1);
        }
        return new Int32Rect(rect.Left, rect.Top, Math.Max(1, rect.Right - rect.Left), Math.Max(1, rect.Bottom - rect.Top));
    }

    public static (double ScaleX, double ScaleY) DpiScaleForPoint(int x, int y)
    {
        try
        {
            var point = new POINT { X = x, Y = y };
            var monitor = MonitorFromPoint(point, 2);
            if (monitor != IntPtr.Zero && GetDpiForMonitor(monitor, 0, out var dpiX, out var dpiY) == 0)
            {
                return (dpiX / 96.0, dpiY / 96.0);
            }
        }
        catch
        {
            // Fall through to the desktop DC fallback.
        }

        var desktopDc = GetDC(IntPtr.Zero);
        if (desktopDc != IntPtr.Zero)
        {
            try
            {
                var dpiX = GetDeviceCaps(desktopDc, LogPixelsX);
                var dpiY = GetDeviceCaps(desktopDc, LogPixelsY);
                if (dpiX > 0 && dpiY > 0)
                {
                    return (dpiX / 96.0, dpiY / 96.0);
                }
            }
            finally
            {
                ReleaseDC(IntPtr.Zero, desktopDc);
            }
        }
        return (1, 1);
    }

    public static (double ScaleX, double ScaleY) DpiScaleForMonitor(IntPtr monitor, Int32Rect bounds)
    {
        if (monitor != IntPtr.Zero)
        {
            try
            {
                if (GetDpiForMonitor(monitor, 0, out var dpiX, out var dpiY) == 0 && dpiX > 0 && dpiY > 0)
                {
                    return (dpiX / 96.0, dpiY / 96.0);
                }
            }
            catch
            {
                // Fall through to point/DC fallback.
            }
        }
        return DpiScaleForPoint(bounds.X + Math.Max(0, bounds.Width / 2), bounds.Y + Math.Max(0, bounds.Height / 2));
    }

    public static IReadOnlyList<(Int32Rect Bounds, double ScaleX, double ScaleY)> MonitorTargets()
    {
        var targets = new List<(Int32Rect Bounds, double ScaleX, double ScaleY)>();
        MonitorEnumProc callback = (IntPtr monitor, IntPtr dc, ref RECT rect, IntPtr data) =>
        {
            var bounds = new Int32Rect(rect.Left, rect.Top, Math.Max(1, rect.Right - rect.Left), Math.Max(1, rect.Bottom - rect.Top));
            var (scaleX, scaleY) = DpiScaleForMonitor(monitor, bounds);
            targets.Add((bounds, scaleX, scaleY));
            return true;
        };
        if (!EnumDisplayMonitors(IntPtr.Zero, IntPtr.Zero, callback, IntPtr.Zero))
        {
            throw LastWin32Error("EnumDisplayMonitors");
        }
        return targets;
    }

    public static IReadOnlyList<Int32Rect> MonitorBounds()
    {
        var bounds = new List<Int32Rect>();
        foreach (var target in MonitorTargets())
        {
            bounds.Add(target.Bounds);
        }
        return bounds;
    }

    public static BitmapSource CaptureRegion(Int32Rect bounds)
    {
        var screenDc = GetDC(IntPtr.Zero);
        if (screenDc == IntPtr.Zero)
        {
            throw LastWin32Error("GetDC");
        }

        var memoryDc = IntPtr.Zero;
        var bitmap = IntPtr.Zero;
        var previous = IntPtr.Zero;
        try
        {
            memoryDc = CreateCompatibleDC(screenDc);
            if (memoryDc == IntPtr.Zero)
            {
                throw LastWin32Error("CreateCompatibleDC");
            }
            bitmap = CreateCompatibleBitmap(screenDc, bounds.Width, bounds.Height);
            if (bitmap == IntPtr.Zero)
            {
                throw LastWin32Error("CreateCompatibleBitmap");
            }
            previous = SelectObject(memoryDc, bitmap);
            if (previous == IntPtr.Zero)
            {
                throw LastWin32Error("SelectObject");
            }
            if (!BitBlt(memoryDc, 0, 0, bounds.Width, bounds.Height, screenDc, bounds.X, bounds.Y, Srccopy | CaptureBlt))
            {
                throw LastWin32Error("BitBlt");
            }
            var source = Imaging.CreateBitmapSourceFromHBitmap(bitmap, IntPtr.Zero, Int32Rect.Empty, BitmapSizeOptions.FromEmptyOptions());
            source.Freeze();
            return source;
        }
        finally
        {
            if (previous != IntPtr.Zero && memoryDc != IntPtr.Zero)
            {
                SelectObject(memoryDc, previous);
            }
            if (bitmap != IntPtr.Zero)
            {
                DeleteObject(bitmap);
            }
            if (memoryDc != IntPtr.Zero)
            {
                DeleteDC(memoryDc);
            }
            ReleaseDC(IntPtr.Zero, screenDc);
        }
    }

    public static Win32Exception LastWin32Error(string operation)
    {
        return new Win32Exception(Marshal.GetLastWin32Error(), operation);
    }

    public static IReadOnlyList<WindowCandidate> EnumerateCaptureTargetWindows()
    {
        var selfPid = GetCurrentProcessId();
        var results = new List<WindowCandidate>();
        EnumWindowsProc callback = (IntPtr hwnd, IntPtr lParam) =>
        {
            if (hwnd == IntPtr.Zero || !IsWindowVisible(hwnd) || IsIconic(hwnd))
            {
                return true;
            }
            _ = GetWindowThreadProcessId(hwnd, out var pid);
            if (pid == 0 || pid == selfPid)
            {
                return true;
            }
            if (IsWindowCloaked(hwnd))
            {
                return true;
            }
            var exStyle = GetWindowExStyle(hwnd);
            if ((exStyle & WsExToolWindow) != 0 && (exStyle & WsExAppWindow) == 0)
            {
                return true;
            }
            var className = ReadWindowClassName(hwnd);
            if (WindowTargetResolver.IsIgnoredClass(className))
            {
                return true;
            }
            if (!GetWindowRect(hwnd, out var rawRect))
            {
                return true;
            }
            var windowBounds = new PixelRect(rawRect.Left, rawRect.Top, rawRect.Right - rawRect.Left, rawRect.Bottom - rawRect.Top);
            if (windowBounds.Width < 16 || windowBounds.Height < 16)
            {
                return true;
            }
            var visibleBounds = TryGetExtendedFrameBounds(hwnd, out var ext) ? ext : windowBounds;
            if (visibleBounds.Width < 16 || visibleBounds.Height < 16)
            {
                return true;
            }
            var title = ReadWindowTitle(hwnd);
            results.Add(new WindowCandidate(hwnd.ToInt64(), pid, title, className, visibleBounds, windowBounds));
            return true;
        };
        EnumWindows(callback, IntPtr.Zero);
        return results;
    }

    public static bool IsWindowAlive(IntPtr hwnd)
    {
        return hwnd != IntPtr.Zero && IsWindow(hwnd);
    }

    public static bool IsWindowMinimized(IntPtr hwnd)
    {
        return hwnd != IntPtr.Zero && IsIconic(hwnd);
    }

    public static bool IsWindowMaximized(IntPtr hwnd)
    {
        return hwnd != IntPtr.Zero && IsZoomed(hwnd);
    }

    public static void HideWindow(IntPtr hwnd)
    {
        if (hwnd != IntPtr.Zero)
        {
            _ = ShowWindow(hwnd, SwHide);
        }
    }

    public static void ShowWindowMaximized(IntPtr hwnd)
    {
        if (hwnd != IntPtr.Zero)
        {
            _ = ShowWindow(hwnd, SwShowMaximized);
        }
    }

    public static IntPtr GetHwndRectAsInt32Rect(IntPtr hwnd, out Int32Rect rect)
    {
        if (hwnd != IntPtr.Zero && GetWindowRect(hwnd, out var raw))
        {
            rect = new Int32Rect(raw.Left, raw.Top, Math.Max(1, raw.Right - raw.Left), Math.Max(1, raw.Bottom - raw.Top));
            return hwnd;
        }
        rect = new Int32Rect(0, 0, 1, 1);
        return IntPtr.Zero;
    }

    public static bool SetWindowExStyleChecked(IntPtr hwnd, long exStyle)
    {
        if (hwnd == IntPtr.Zero)
        {
            return false;
        }
        Marshal.SetLastPInvokeError(0);
        var prev = SetWindowLongPtr(hwnd, GwlExStyle, new IntPtr(exStyle));
        var err = Marshal.GetLastWin32Error();
        if (prev == IntPtr.Zero && err != 0)
        {
            return false;
        }
        _ = SetWindowPos(hwnd, IntPtr.Zero, 0, 0, 0, 0, SwpNoMove | SwpNoSize | (uint)SwpNoZOrder | SwpNoActivate | SwpFrameChanged);
        return true;
    }

    public static void ApplyWin11RoundedCorners(IntPtr hwnd, uint? borderColorBgr = null)
    {
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        try
        {
            var preference = DwmwcpRound;
            _ = DwmSetWindowAttribute(hwnd, DwmwaWindowCornerPreference, ref preference, Marshal.SizeOf<int>());
            if (borderColorBgr.HasValue)
            {
                var color = borderColorBgr.Value;
                _ = DwmSetWindowAttribute(hwnd, DwmwaBorderColor, ref color, Marshal.SizeOf<uint>());
            }
        }
        catch
        {
            // Windows 10 builds ignore Windows 11 corner/border attributes gracefully.
        }
    }

    public static bool SetHwndLayeredAlpha(IntPtr hwnd, double opacity, bool clickThrough)
    {
        if (hwnd == IntPtr.Zero)
        {
            return false;
        }
        var exStyle = GetWindowExStyle(hwnd) | WsExLayered | WsExToolWindow;
        if (clickThrough)
        {
            exStyle |= WsExTransparent;
        }
        else
        {
            exStyle &= ~WsExTransparent;
        }
        SetWindowExStyle(hwnd, exStyle);
        var alpha = (byte)Math.Clamp((int)Math.Round(opacity * 255.0), 40, 255);
        return SetLayeredWindowAttributes(hwnd, 0, alpha, LwaAlpha);
    }

    public static IntPtr LoadArrowCursor()
    {
        return LoadCursorW(IntPtr.Zero, new IntPtr(IdcArrow));
    }

    public static IntPtr CreateSolidBrushRgb(byte red, byte green, byte blue)
    {
        uint colorRef = (uint)(red | (green << 8) | (blue << 16));
        return CreateSolidBrush(colorRef);
    }

    public static uint GetWindowProcessId(IntPtr hwnd)
    {
        if (hwnd == IntPtr.Zero)
        {
            return 0;
        }
        _ = GetWindowThreadProcessId(hwnd, out var pid);
        return pid;
    }

    public static bool TryGetWindowBounds(IntPtr hwnd, out PixelRect bounds)
    {
        if (hwnd != IntPtr.Zero && GetWindowRect(hwnd, out var rect))
        {
            bounds = new PixelRect(rect.Left, rect.Top, Math.Max(0, rect.Right - rect.Left), Math.Max(0, rect.Bottom - rect.Top));
            return !bounds.IsEmpty;
        }
        bounds = new PixelRect(0, 0, 0, 0);
        return false;
    }

    public static long GetWindowExStyle(IntPtr hwnd)
    {
        return hwnd == IntPtr.Zero ? 0 : GetWindowLongPtr(hwnd, GwlExStyle).ToInt64();
    }

    public static void SetWindowExStyle(IntPtr hwnd, long exStyle)
    {
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        _ = SetWindowLongPtr(hwnd, GwlExStyle, new IntPtr(exStyle));
        _ = SetWindowPos(hwnd, IntPtr.Zero, 0, 0, 0, 0, SwpNoMove | SwpNoSize | SwpNoZOrder | SwpNoActivate | SwpFrameChanged);
    }

    public static void ShowWindowNoActivate(IntPtr hwnd)
    {
        if (hwnd != IntPtr.Zero)
        {
            _ = ShowWindow(hwnd, SwShowNoActivate);
        }
    }

    public static IntPtr CurrentExternalForegroundWindow()
    {
        var hwnd = GetForegroundWindow();
        if (hwnd == IntPtr.Zero || !IsWindow(hwnd) || !IsWindowVisible(hwnd) || IsIconic(hwnd))
        {
            return IntPtr.Zero;
        }
        _ = GetWindowThreadProcessId(hwnd, out var pid);
        if (pid == 0 || pid == (uint)Environment.ProcessId)
        {
            return IntPtr.Zero;
        }
        return hwnd;
    }

    public static void RestoreForegroundIfVisible(IntPtr hwnd)
    {
        if (hwnd == IntPtr.Zero || !IsWindow(hwnd) || !IsWindowVisible(hwnd) || IsIconic(hwnd))
        {
            return;
        }
        _ = SetForegroundWindow(hwnd);
    }

    public static void RestoreAndFocusWindow(IntPtr hwnd)
    {
        if (hwnd == IntPtr.Zero || !IsWindow(hwnd))
        {
            return;
        }
        if (IsIconic(hwnd))
        {
            _ = ShowWindow(hwnd, SwRestore);
        }
        else
        {
            _ = ShowWindow(hwnd, SwShow);
        }
        var foreground = GetForegroundWindow();
        var foregroundThread = foreground == IntPtr.Zero ? 0u : GetWindowThreadProcessId(foreground, out _);
        var targetThread = GetWindowThreadProcessId(hwnd, out _);
        var attached = false;
        try
        {
            if (foregroundThread != 0 && foregroundThread != targetThread)
            {
                attached = AttachThreadInput(foregroundThread, targetThread, true);
            }
            _ = BringWindowToTop(hwnd);
            _ = SetForegroundWindow(hwnd);
        }
        finally
        {
            if (attached)
            {
                _ = AttachThreadInput(foregroundThread, targetThread, false);
            }
        }
    }

    public static void ApplyWin11RoundedCorners(System.Windows.Window window, uint? borderColorBgr = null)
    {
        ApplyWin11RoundedCorners(new WindowInteropHelper(window).Handle, borderColorBgr);
    }

    public static void SetWindowNoActivate(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var exStyle = GetWindowExStyle(hwnd);
        SetWindowExStyle(hwnd, exStyle | WsExNoActivate | WsExToolWindow);
    }

    public static void SetWindowClickThroughOverlay(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var exStyle = GetWindowExStyle(hwnd);
        SetWindowExStyle(hwnd, exStyle | WsExTransparent | WsExNoActivate | WsExToolWindow);
    }

    public static void SetWindowInteractiveOverlay(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var exStyle = GetWindowExStyle(hwnd);
        SetWindowExStyle(hwnd, (exStyle & ~WsExTransparent) | WsExNoActivate | WsExToolWindow);
    }

    public static bool IsVirtualKeyDown(int virtualKey)
    {
        return (GetAsyncKeyState(virtualKey) & 0x8000) != 0;
    }

    public static bool TryRegisterGlobalHotKey(IntPtr hwnd, int id, uint modifiers, uint virtualKey)
    {
        return hwnd != IntPtr.Zero && RegisterHotKey(hwnd, id, modifiers, virtualKey);
    }

    public static void TryUnregisterGlobalHotKey(IntPtr hwnd, int id)
    {
        if (hwnd != IntPtr.Zero)
        {
            _ = UnregisterHotKey(hwnd, id);
        }
    }

    public static void SetWindowExcludeFromCapture(System.Windows.Window window)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        try
        {
            _ = SetWindowDisplayAffinity(hwnd, WdaExcludeFromCapture);
        }
        catch
        {
            // Older Windows 10 builds may not support WDA_EXCLUDEFROMCAPTURE.
        }
    }

    public static void SetWindowLayeredAlpha(System.Windows.Window window, double opacity, bool clickThrough)
    {
        var hwnd = new WindowInteropHelper(window).Handle;
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var exStyle = GetWindowExStyle(hwnd) | WsExLayered | WsExToolWindow;
        if (clickThrough)
        {
            exStyle |= WsExTransparent;
        }
        else
        {
            exStyle &= ~WsExTransparent;
        }
        SetWindowExStyle(hwnd, exStyle);
        var alpha = (byte)Math.Clamp((int)Math.Round(opacity * 255.0), 40, 255);
        _ = SetLayeredWindowAttributes(hwnd, 0, alpha, LwaAlpha);
    }

    public static bool TryRegisterDwmThumbnail(IntPtr destHwnd, IntPtr srcHwnd, out IntPtr thumbnailHandle)
    {
        thumbnailHandle = IntPtr.Zero;
        if (destHwnd == IntPtr.Zero || srcHwnd == IntPtr.Zero)
        {
            return false;
        }
        return DwmRegisterThumbnail(destHwnd, srcHwnd, out thumbnailHandle) == 0 && thumbnailHandle != IntPtr.Zero;
    }

    public static void UnregisterDwmThumbnail(IntPtr thumbnailHandle)
    {
        if (thumbnailHandle != IntPtr.Zero)
        {
            _ = DwmUnregisterThumbnail(thumbnailHandle);
        }
    }

    public static bool TryQueryDwmThumbnailSourceSize(IntPtr thumbnailHandle, out int width, out int height)
    {
        width = 0;
        height = 0;
        if (thumbnailHandle == IntPtr.Zero)
        {
            return false;
        }
        if (DwmQueryThumbnailSourceSize(thumbnailHandle, out var size) == 0 && size.CX > 0 && size.CY > 0)
        {
            width = size.CX;
            height = size.CY;
            return true;
        }
        return false;
    }

    public static bool UpdateDwmThumbnail(IntPtr thumbnailHandle, PixelRect source, PixelRect destination, byte opacity = 255)
    {
        if (thumbnailHandle == IntPtr.Zero || source.IsEmpty || destination.IsEmpty)
        {
            return false;
        }
        var props = new DWM_THUMBNAIL_PROPERTIES
        {
            dwFlags = DwmTnpRectSource | DwmTnpRectDestination | DwmTnpOpacity | DwmTnpVisible | DwmTnpSourceClientAreaOnly,
            rcSource = new RECT { Left = source.X, Top = source.Y, Right = source.Right, Bottom = source.Bottom },
            rcDestination = new RECT { Left = destination.X, Top = destination.Y, Right = destination.Right, Bottom = destination.Bottom },
            opacity = opacity,
            fVisible = true,
            fSourceClientAreaOnly = false
        };
        return DwmUpdateThumbnailProperties(thumbnailHandle, ref props) == 0;
    }

    private static bool IsWindowCloaked(IntPtr hwnd)
    {
        try
        {
            return DwmGetWindowAttribute(hwnd, DwmwaCloaked, out int cloaked, Marshal.SizeOf<int>()) == 0 && cloaked != 0;
        }
        catch
        {
            return false;
        }
    }

    private static bool TryGetExtendedFrameBounds(IntPtr hwnd, out PixelRect bounds)
    {
        bounds = new PixelRect(0, 0, 0, 0);
        try
        {
            if (DwmGetWindowAttribute(hwnd, DwmwaExtendedFrameBounds, out RECT rect, Marshal.SizeOf<RECT>()) == 0)
            {
                bounds = new PixelRect(rect.Left, rect.Top, Math.Max(0, rect.Right - rect.Left), Math.Max(0, rect.Bottom - rect.Top));
                return !bounds.IsEmpty;
            }
        }
        catch
        {
            // Fall back to GetWindowRect.
        }
        return false;
    }

    public static string ReadWindowTitle(IntPtr hwnd)
    {
        var buffer = new StringBuilder(256);
        var length = GetWindowTextW(hwnd, buffer, buffer.Capacity);
        return length > 0 ? buffer.ToString(0, length).Trim() : "";
    }

    private static string ReadWindowClassName(IntPtr hwnd)
    {
        var buffer = new StringBuilder(128);
        var length = GetClassNameW(hwnd, buffer, buffer.Capacity);
        return length > 0 ? buffer.ToString(0, length).Trim() : "";
    }

    private static IntPtr GetWindowLongPtr(IntPtr hwnd, int index)
    {
        return IntPtr.Size == 8 ? GetWindowLongPtrW(hwnd, index) : new IntPtr(GetWindowLongW(hwnd, index));
    }

    private static IntPtr SetWindowLongPtr(IntPtr hwnd, int index, IntPtr value)
    {
        return IntPtr.Size == 8 ? SetWindowLongPtrW(hwnd, index, value) : new IntPtr(SetWindowLongW(hwnd, index, value.ToInt32()));
    }

    [LibraryImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool SetProcessDpiAwarenessContext(IntPtr dpiContext);

    [LibraryImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool GetCursorPos(out POINT point);

    [LibraryImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static partial bool SetWindowPos(IntPtr hwnd, IntPtr hwndInsertAfter, int x, int y, int cx, int cy, uint flags);

    [LibraryImport("user32.dll")]
    private static partial IntPtr GetForegroundWindow();

    [LibraryImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool SetForegroundWindow(IntPtr hwnd);

    [LibraryImport("user32.dll")]
    private static partial IntPtr SetActiveWindow(IntPtr hwnd);

    [LibraryImport("user32.dll")]
    private static partial IntPtr SetFocus(IntPtr hwnd);

    [LibraryImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool BringWindowToTop(IntPtr hwnd);

    [LibraryImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool ShowWindow(IntPtr hwnd, int cmdShow);

    [LibraryImport("user32.dll")]
    private static partial uint GetWindowThreadProcessId(IntPtr hwnd, out uint processId);

    [LibraryImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool AttachThreadInput(uint idAttach, uint idAttachTo, [MarshalAs(UnmanagedType.Bool)] bool attach);

    [LibraryImport("user32.dll")]
    public static partial IntPtr MonitorFromPoint(POINT point, uint flags);

    [LibraryImport("shcore.dll")]
    public static partial int GetDpiForMonitor(IntPtr hmonitor, int dpiType, out uint dpiX, out uint dpiY);

    [LibraryImport("gdi32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static partial bool DeleteObject(IntPtr hObject);

    [LibraryImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static partial bool ReleaseCapture();

    [LibraryImport("user32.dll")]
    public static partial IntPtr SendMessageW(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam);

    [LibraryImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static partial bool GetWindowRect(IntPtr hwnd, out RECT rect);

    private delegate bool MonitorEnumProc(IntPtr hMonitor, IntPtr hdcMonitor, ref RECT lprcMonitor, IntPtr dwData);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EnumDisplayMonitors(IntPtr hdc, IntPtr clipRect, MonitorEnumProc callback, IntPtr data);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern IntPtr GetDC(IntPtr hwnd);

    [DllImport("user32.dll")]
    private static extern int ReleaseDC(IntPtr hwnd, IntPtr hdc);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr CreateCompatibleDC(IntPtr hdc);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr CreateCompatibleBitmap(IntPtr hdc, int cx, int cy);

    [DllImport("gdi32.dll", SetLastError = true)]
    private static extern IntPtr SelectObject(IntPtr hdc, IntPtr hObject);

    [DllImport("gdi32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool BitBlt(IntPtr hdc, int x, int y, int cx, int cy, IntPtr hdcSrc, int x1, int y1, uint rop);

    [DllImport("gdi32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DeleteDC(IntPtr hdc);

    [DllImport("gdi32.dll")]
    private static extern int GetDeviceCaps(IntPtr hdc, int index);

    private delegate bool EnumWindowsProc(IntPtr hwnd, IntPtr lParam);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool EnumWindows(EnumWindowsProc callback, IntPtr lParam);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsWindow(IntPtr hwnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsWindowVisible(IntPtr hwnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsIconic(IntPtr hwnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsZoomed(IntPtr hwnd);

    public delegate IntPtr NativeWndProc(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam);

    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    public struct WNDCLASSEX
    {
        public uint cbSize;
        public uint style;
        public NativeWndProc lpfnWndProc;
        public int cbClsExtra;
        public int cbWndExtra;
        public IntPtr hInstance;
        public IntPtr hIcon;
        public IntPtr hCursor;
        public IntPtr hbrBackground;
        public string? lpszMenuName;
        public string lpszClassName;
        public IntPtr hIconSm;
    }

    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern ushort RegisterClassExW(ref WNDCLASSEX lpwcx);

    [DllImport("user32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
    public static extern IntPtr CreateWindowExW(
        uint dwExStyle,
        string lpClassName,
        string lpWindowName,
        uint dwStyle,
        int x,
        int y,
        int nWidth,
        int nHeight,
        IntPtr hWndParent,
        IntPtr hMenu,
        IntPtr hInstance,
        IntPtr lpParam);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    public static extern bool DestroyWindow(IntPtr hwnd);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr DefWindowProcW(IntPtr hwnd, uint msg, IntPtr wParam, IntPtr lParam);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern IntPtr LoadCursorW(IntPtr hInstance, IntPtr lpCursorName);

    [DllImport("gdi32.dll")]
    private static extern IntPtr CreateSolidBrush(uint color);

    [DllImport("kernel32.dll", CharSet = CharSet.Unicode)]
    public static extern IntPtr GetModuleHandleW(string? lpModuleName);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongPtrW", SetLastError = true)]
    private static extern IntPtr SetWindowLongPtrW(IntPtr hwnd, int index, IntPtr newLong);

    [DllImport("user32.dll", EntryPoint = "SetWindowLongW", SetLastError = true)]
    private static extern int SetWindowLongW(IntPtr hwnd, int index, int newLong);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetWindowTextW(IntPtr hwnd, StringBuilder text, int maxCount);

    [DllImport("user32.dll", CharSet = CharSet.Unicode)]
    private static extern int GetClassNameW(IntPtr hwnd, StringBuilder className, int maxCount);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongPtrW")]
    private static extern IntPtr GetWindowLongPtrW(IntPtr hwnd, int index);

    [DllImport("user32.dll", EntryPoint = "GetWindowLongW")]
    private static extern int GetWindowLongW(IntPtr hwnd, int index);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetLayeredWindowAttributes(IntPtr hwnd, uint crKey, byte bAlpha, uint dwFlags);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetWindowDisplayAffinity(IntPtr hwnd, uint dwAffinity);

    [DllImport("user32.dll")]
    private static extern short GetAsyncKeyState(int vKey);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetCursorPos(int x, int y);

    [DllImport("user32.dll")]
    private static extern IntPtr WindowFromPoint(POINT point);

    [DllImport("user32.dll")]
    private static extern IntPtr GetAncestor(IntPtr hwnd, uint gaFlags);

    [DllImport("user32.dll", SetLastError = true)]
    private static extern uint SendInput(uint cInputs, [In] INPUT[] pInputs, int cbSize);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool RegisterHotKey(IntPtr hWnd, int id, uint fsModifiers, uint vk);

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool UnregisterHotKey(IntPtr hWnd, int id);

    [DllImport("kernel32.dll")]
    private static extern uint GetCurrentProcessId();

    [DllImport("dwmapi.dll")]
    private static extern int DwmRegisterThumbnail(IntPtr hwndDestination, IntPtr hwndSource, out IntPtr phThumbnailId);

    [DllImport("dwmapi.dll")]
    private static extern int DwmUnregisterThumbnail(IntPtr hThumbnailId);

    [DllImport("dwmapi.dll")]
    private static extern int DwmUpdateThumbnailProperties(IntPtr hThumbnailId, ref DWM_THUMBNAIL_PROPERTIES ptnProperties);

    [DllImport("dwmapi.dll")]
    private static extern int DwmQueryThumbnailSourceSize(IntPtr hThumbnailId, out PSIZE pSize);

    [DllImport("dwmapi.dll")]
    private static extern int DwmGetWindowAttribute(IntPtr hwnd, int dwAttribute, out int pvAttribute, int cbAttribute);

    [DllImport("dwmapi.dll")]
    private static extern int DwmGetWindowAttribute(IntPtr hwnd, int dwAttribute, out RECT pvAttribute, int cbAttribute);

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int dwAttribute, ref int pvAttribute, int cbAttribute);

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int dwAttribute, ref uint pvAttribute, int cbAttribute);

    [StructLayout(LayoutKind.Sequential)]
    public struct POINT
    {
        public int X;
        public int Y;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct PSIZE
    {
        public int CX;
        public int CY;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct DWM_THUMBNAIL_PROPERTIES
    {
        public uint dwFlags;
        public RECT rcDestination;
        public RECT rcSource;
        public byte opacity;
        [MarshalAs(UnmanagedType.Bool)]
        public bool fVisible;
        [MarshalAs(UnmanagedType.Bool)]
        public bool fSourceClientAreaOnly;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct RECT
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct INPUT
    {
        public uint type;
        public INPUTUNION u;
    }

    [StructLayout(LayoutKind.Explicit)]
    private struct INPUTUNION
    {
        [FieldOffset(0)] public MOUSEINPUT mi;
        [FieldOffset(0)] public KEYBDINPUT ki;
        [FieldOffset(0)] public HARDWAREINPUT hi;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MOUSEINPUT
    {
        public int dx;
        public int dy;
        public uint mouseData;
        public uint dwFlags;
        public uint time;
        public UIntPtr dwExtraInfo;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct KEYBDINPUT
    {
        public ushort wVk;
        public ushort wScan;
        public uint dwFlags;
        public uint time;
        public UIntPtr dwExtraInfo;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct HARDWAREINPUT
    {
        public uint uMsg;
        public ushort wParamL;
        public ushort wParamH;
    }

    [DllImport("kernel32.dll")]
    private static extern IntPtr GetCurrentProcess();

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern bool SetProcessWorkingSetSize(IntPtr hProcess, IntPtr dwMinimumWorkingSetSize, IntPtr dwMaximumWorkingSetSize);

    public static void TrimWorkingSet()
    {
        try
        {
            SetProcessWorkingSetSize(GetCurrentProcess(), new IntPtr(-1), new IntPtr(-1));
        }
        catch
        {
            // Best-effort OS working-set trim when idle.
        }
    }
}
