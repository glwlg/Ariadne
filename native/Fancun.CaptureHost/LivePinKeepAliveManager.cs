namespace Fancun.CaptureHost;

/// <summary>
/// Keeps target windows actively rendering in the background by stowing them at a 2px edge anchor
/// (without minimizing them) and hiding them from taskbar/Alt-Tab. Persists original geometry to disk
/// so even an unexpected process crash automatically restores windows on next startup.
/// </summary>
internal static class LivePinKeepAliveManager
{
    private sealed class ActiveStow
    {
        public required LivePinRecoveryRecord Record { get; init; }
        public int RefCount { get; set; }
    }

    private static readonly object Gate = new();
    private static readonly Dictionary<long, ActiveStow> Active = new();

    public static bool IsStowed(IntPtr hwnd)
    {
        if (hwnd == IntPtr.Zero) return false;
        lock (Gate)
        {
            return Active.ContainsKey(hwnd.ToInt64());
        }
    }

    public static bool Acquire(IntPtr hwnd)
    {
        if (!NativeMethods.IsWindowAlive(hwnd))
        {
            return false;
        }
        var key = hwnd.ToInt64();
        lock (Gate)
        {
            if (Active.TryGetValue(key, out var existing))
            {
                existing.RefCount++;
                ApplyEdgeAnchor(hwnd, existing.Record);
                return true;
            }

            var wasMinimized = NativeMethods.IsWindowMinimized(hwnd);
            var wasMaximized = NativeMethods.IsWindowMaximized(hwnd);
            if (wasMinimized || wasMaximized)
            {
                NativeMethods.ShowWindowNoActivate(hwnd);
            }

            if (!NativeMethods.TryGetWindowBounds(hwnd, out var originalBounds))
            {
                return false;
            }

            var pid = NativeMethods.GetWindowProcessId(hwnd);
            var originalExStyle = NativeMethods.GetWindowExStyle(hwnd);
            var record = new LivePinRecoveryRecord
            {
                Handle = key,
                ProcessId = pid,
                OriginalX = originalBounds.X,
                OriginalY = originalBounds.Y,
                OriginalWidth = originalBounds.Width,
                OriginalHeight = originalBounds.Height,
                OriginalExStyle = originalExStyle,
                WasMinimized = wasMinimized,
                WasMaximized = wasMaximized,
                StowedAtUnixMs = DateTimeOffset.UtcNow.ToUnixTimeMilliseconds()
            };

            if (!ApplyEdgeAnchor(hwnd, record))
            {
                if (wasMaximized)
                {
                    NativeMethods.ShowWindowMaximized(hwnd);
                }
                return false;
            }

            Active[key] = new ActiveStow { Record = record, RefCount = 1 };
            PersistLocked();
            return true;
        }
    }

    public static void Release(IntPtr hwnd, bool bringToFront = false)
    {
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var key = hwnd.ToInt64();
        LivePinRecoveryRecord? toRestore = null;
        lock (Gate)
        {
            if (!Active.TryGetValue(key, out var existing))
            {
                if (bringToFront)
                {
                    NativeMethods.RestoreAndFocusWindow(hwnd);
                }
                return;
            }
            existing.RefCount--;
            if (existing.RefCount <= 0)
            {
                Active.Remove(key);
                toRestore = existing.Record;
                PersistLocked();
            }
        }

        if (toRestore != null)
        {
            RestoreRecord(toRestore, bringToFront);
        }
        else if (bringToFront)
        {
            NativeMethods.RestoreAndFocusWindow(hwnd);
        }
    }

    public static void ForceRestore(IntPtr hwnd, bool bringToFront)
    {
        if (hwnd == IntPtr.Zero)
        {
            return;
        }
        var key = hwnd.ToInt64();
        LivePinRecoveryRecord? toRestore = null;
        lock (Gate)
        {
            if (Active.Remove(key, out var existing))
            {
                toRestore = existing.Record;
                PersistLocked();
            }
        }
        if (toRestore != null)
        {
            RestoreRecord(toRestore, bringToFront);
        }
        else if (bringToFront)
        {
            NativeMethods.RestoreAndFocusWindow(hwnd);
        }
    }

    public static void EnsureStillAnchored(IntPtr hwnd)
    {
        if (hwnd == IntPtr.Zero || !NativeMethods.IsWindowAlive(hwnd))
        {
            return;
        }
        LivePinRecoveryRecord? record;
        lock (Gate)
        {
            if (!Active.TryGetValue(hwnd.ToInt64(), out var existing))
            {
                return;
            }
            record = existing.Record;
        }
        if (NativeMethods.IsWindowMinimized(hwnd) || NativeMethods.IsWindowMaximized(hwnd))
        {
            NativeMethods.ShowWindowNoActivate(hwnd);
            _ = ApplyEdgeAnchor(hwnd, record);
        }
    }

    public static void RestoreAllActive()
    {
        List<LivePinRecoveryRecord> records;
        lock (Gate)
        {
            if (Active.Count == 0)
            {
                return;
            }
            records = Active.Values.Select(entry => entry.Record).ToList();
            Active.Clear();
            PersistLocked();
        }
        foreach (var record in records)
        {
            RestoreRecord(record, bringToFront: false);
        }
    }

    public static void RecoverOrphanedWindows()
    {
        var records = LivePinRecoveryStore.Load();
        if (records.Count == 0)
        {
            return;
        }
        foreach (var record in records)
        {
            var hwnd = new IntPtr(record.Handle);
            if (!NativeMethods.IsWindowAlive(hwnd))
            {
                continue;
            }
            if (record.ProcessId != 0 && NativeMethods.GetWindowProcessId(hwnd) != record.ProcessId)
            {
                continue;
            }
            RestoreRecord(record, bringToFront: false);
        }
        LivePinRecoveryStore.Save([]);
    }

    private static bool ApplyEdgeAnchor(IntPtr hwnd, LivePinRecoveryRecord record)
    {
        var monitors = NativeMethods.MonitorBounds()
            .Select(m => new PixelRect(m.X, m.Y, m.Width, m.Height))
            .ToList();
        var windowRect = new PixelRect(record.OriginalX, record.OriginalY, record.OriginalWidth, record.OriginalHeight);
        var (anchorX, anchorY) = LivePinKeepAlivePlanner.ComputeEdgeAnchorPosition(windowRect, monitors);

        // Explorer only removes a visible window from the taskbar when WS_EX_TOOLWINDOW is toggled while hidden.
        var stowedExStyle = (record.OriginalExStyle | NativeMethods.WsExToolWindow) & ~NativeMethods.WsExAppWindow;
        NativeMethods.HideWindow(hwnd);
        var exOk = NativeMethods.SetWindowExStyleChecked(hwnd, stowedExStyle);
        NativeMethods.ShowWindowNoActivate(hwnd);

        var moved = NativeMethods.SetWindowPos(
            hwnd,
            NativeMethods.HwndBottom,
            anchorX,
            anchorY,
            Math.Max(1, record.OriginalWidth),
            Math.Max(1, record.OriginalHeight),
            NativeMethods.SwpNoActivate | NativeMethods.SwpShowWindow);
        return exOk || moved;
    }

    private static void RestoreRecord(LivePinRecoveryRecord record, bool bringToFront)
    {
        var hwnd = new IntPtr(record.Handle);
        if (!NativeMethods.IsWindowAlive(hwnd))
        {
            return;
        }
        if (record.ProcessId != 0 && NativeMethods.GetWindowProcessId(hwnd) != record.ProcessId)
        {
            return;
        }

        NativeMethods.HideWindow(hwnd);
        NativeMethods.SetWindowExStyle(hwnd, record.OriginalExStyle);
        NativeMethods.SetWindowPos(
            hwnd,
            IntPtr.Zero,
            record.OriginalX,
            record.OriginalY,
            Math.Max(1, record.OriginalWidth),
            Math.Max(1, record.OriginalHeight),
            (uint)NativeMethods.SwpNoZOrder | NativeMethods.SwpNoActivate | NativeMethods.SwpFrameChanged);
        if (record.WasMaximized)
        {
            NativeMethods.ShowWindowMaximized(hwnd);
        }
        else
        {
            NativeMethods.ShowWindowNoActivate(hwnd);
        }

        if (bringToFront)
        {
            NativeMethods.RestoreAndFocusWindow(hwnd);
        }
    }

    private static void PersistLocked()
    {
        LivePinRecoveryStore.Save(Active.Values.Select(entry => entry.Record).ToList());
    }
}
