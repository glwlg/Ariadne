namespace Fancun.CaptureHost;

internal enum OverlayClipboardMode
{
    None,
    DirectNativeWrite,
    RedactCopyCallback
}

internal static class CaptureClipboardPolicy
{
    public static bool ShouldWriteClipboard(string action, bool autoCopy)
    {
        return action switch
        {
            "copy" => true,
            "redact_copy" => true,
            "pin" => autoCopy,
            "save_as" => autoCopy,
            _ => false
        };
    }

    public static OverlayClipboardMode ResolveMode(string action, bool autoCopy, bool directClipboardCopy)
    {
        if (action == "redact_copy")
        {
            return OverlayClipboardMode.RedactCopyCallback;
        }
        if (!ShouldWriteClipboard(action, autoCopy))
        {
            return OverlayClipboardMode.None;
        }
        return directClipboardCopy
            ? OverlayClipboardMode.DirectNativeWrite
            : OverlayClipboardMode.RedactCopyCallback;
    }
}
