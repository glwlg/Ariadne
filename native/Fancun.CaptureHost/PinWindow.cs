using System.IO;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Controls.Primitives;
using System.Windows.Input;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using WpfBrushes = System.Windows.Media.Brushes;
using WpfImage = System.Windows.Controls.Image;

namespace Fancun.CaptureHost;

internal sealed class PinWindow : Window
{
    private const double MinZoom = 0.20;
    private const double MaxZoom = 4.0;
    private const double WheelZoomFactor = 1.12;
    private const int ShadowPadding = 10;

    private readonly byte[] _pngBytes;
    private readonly BitmapSource _image;
    private readonly string _nativePinId;
    private readonly string _callbackPipeName;
    private readonly Border _imageFrame;
    private readonly WpfImage _imageView;
    private readonly ScrollViewer? _scrollViewer;
    private readonly Border _feedback;
    private readonly TextBlock _feedbackText;
    private readonly DispatcherTimer _feedbackTimer;
    private readonly int _baseWidth;
    private readonly int _baseHeight;
    private readonly int _viewportWidth;
    private readonly int _viewportHeight;
    private readonly bool _isScrollable;
    private readonly double _scaleX;
    private readonly double _scaleY;
    private readonly Int32Rect _monitorBounds;
    private string _ocrText = "";
    private string _tempImagePath = "";
    private double _zoom = 1.0;
    private bool _shadowEnabled = true;

    public PinWindow(byte[] pngBytes, int x, int y, int width, int height, string nativePinId, string callbackPipeName)
    {
        _pngBytes = pngBytes;
        _nativePinId = nativePinId.Trim();
        _callbackPipeName = callbackPipeName.Trim();
        _image = LoadImage(pngBytes);

        // Always respect true image pixel dimensions so long/tall screenshots never squash or blur.
        _baseWidth = Math.Max(1, _image.PixelWidth > 0 ? _image.PixelWidth : width);
        _baseHeight = Math.Max(1, _image.PixelHeight > 0 ? _image.PixelHeight : height);

        _monitorBounds = FindMonitorBounds(x, y);
        var maxViewportW = Math.Max(320, (int)Math.Round(_monitorBounds.Width * 0.85));
        var maxViewportH = Math.Max(320, (int)Math.Round(_monitorBounds.Height * 0.85));
        _isScrollable = _baseHeight > maxViewportH || _baseWidth > maxViewportW;
        _viewportWidth = _isScrollable ? Math.Min(_baseWidth + 18, maxViewportW) : Math.Max(1, width);
        _viewportHeight = _isScrollable ? Math.Min(_baseHeight, maxViewportH) : Math.Max(1, height);

        Title = "截图贴图";
        WindowStyle = WindowStyle.None;
        ResizeMode = ResizeMode.NoResize;
        ShowInTaskbar = false;
        Topmost = true;
        AllowsTransparency = true;
        Background = WpfBrushes.Transparent;
        Cursor = Cursors.Arrow;
        Focusable = true;
        MinWidth = 1;
        MinHeight = 1;

        var scale = NativeMethods.DpiScaleForPoint(x, y);
        _scaleX = Math.Max(0.1, scale.ScaleX);
        _scaleY = Math.Max(0.1, scale.ScaleY);

        var clampedX = _isScrollable
            ? Math.Clamp(x, _monitorBounds.X + ShadowPadding, Math.Max(_monitorBounds.X + ShadowPadding, _monitorBounds.X + _monitorBounds.Width - _viewportWidth - ShadowPadding))
            : x;
        var clampedY = _isScrollable
            ? Math.Clamp(y, _monitorBounds.Y + ShadowPadding, Math.Max(_monitorBounds.Y + ShadowPadding, _monitorBounds.Y + _monitorBounds.Height - _viewportHeight - ShadowPadding))
            : y;

        Width = Math.Max(1, (_viewportWidth + ShadowPadding * 2) / _scaleX);
        Height = Math.Max(1, (_viewportHeight + ShadowPadding * 2) / _scaleY);
        Left = (clampedX - ShadowPadding) / _scaleX;
        Top = (clampedY - ShadowPadding) / _scaleY;

        _imageView = new WpfImage
        {
            Source = _image,
            Stretch = Stretch.Uniform,
            SnapsToDevicePixels = true,
            UseLayoutRounding = true
        };
        RenderOptions.SetBitmapScalingMode(_imageView, BitmapScalingMode.HighQuality);

        UIElement frameChild;
        if (_isScrollable)
        {
            UpdateScrollableImageSize();
            _scrollViewer = new ScrollViewer
            {
                Content = _imageView,
                HorizontalScrollBarVisibility = ScrollBarVisibility.Auto,
                VerticalScrollBarVisibility = ScrollBarVisibility.Auto,
                Background = NativeVisuals.Brush(255, 255, 255),
                CanContentScroll = false,
                PanningMode = PanningMode.Both
            };
            frameChild = _scrollViewer;
        }
        else
        {
            frameChild = _imageView;
        }

        _imageFrame = new Border
        {
            Background = _isScrollable ? NativeVisuals.Brush(255, 255, 255) : WpfBrushes.Transparent,
            BorderBrush = _isScrollable ? NativeVisuals.Brush(229, 229, 229) : WpfBrushes.Transparent,
            BorderThickness = _isScrollable ? new Thickness(1) : new Thickness(0),
            Child = frameChild
        };
        ApplyShadowState();

        _feedbackText = new TextBlock
        {
            Foreground = WpfBrushes.White,
            FontSize = 12,
            TextWrapping = TextWrapping.NoWrap,
            Margin = new Thickness(10, 5, 10, 5)
        };
        _feedback = new Border
        {
            Background = new SolidColorBrush(Color.FromArgb(215, 18, 24, 38)),
            CornerRadius = new CornerRadius(6),
            HorizontalAlignment = HorizontalAlignment.Center,
            VerticalAlignment = VerticalAlignment.Bottom,
            Margin = new Thickness(8),
            Child = _feedbackText,
            Visibility = Visibility.Collapsed,
            IsHitTestVisible = false
        };

        var root = new Grid();
        root.Children.Add(_imageFrame);
        root.Children.Add(_feedback);
        Content = root;

        _feedbackTimer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(1800) };
        _feedbackTimer.Tick += (_, _) =>
        {
            _feedbackTimer.Stop();
            _feedback.Visibility = Visibility.Collapsed;
        };

        SourceInitialized += (_, _) => PlaceWindowSizeAndOrigin(clampedX, clampedY, _viewportWidth, _viewportHeight);
        Loaded += (_, _) =>
        {
            Focus();
            if (_isScrollable)
            {
                ShowFeedback("滚轮浏览长图 · Ctrl+滚轮缩放 · 双击关闭");
            }
        };
        Closed += (_, _) => DeleteTempImage();
        PreviewMouseLeftButtonDown += HandleLeftButtonDown;
        PreviewMouseWheel += HandleMouseWheel;
        PreviewKeyDown += HandleKeyDown;
        ContextMenuOpening += (_, _) => ContextMenu = BuildContextMenu();
        ContextMenu = BuildContextMenu();
    }

    private ContextMenu BuildContextMenu()
    {
        var menu = new ContextMenu();
        menu.Items.Add(MenuItem("复制图片", (_, _) => CopyImage()));
        menu.Items.Add(MenuItem("OCR 文字识别", async (_, _) => await RecognizeOcrAsync(), _callbackPipeName.Length == 0));
        menu.Items.Add(MenuItem("复制 OCR 全文", (_, _) => CopyOcrText(), string.IsNullOrWhiteSpace(_ocrText)));
        menu.Items.Add(new Separator());
        menu.Items.Add(MenuItem("放大", (_, _) => ZoomByFactor(WheelZoomFactor), _zoom >= MaxZoom - 0.001));
        menu.Items.Add(MenuItem("缩小", (_, _) => ZoomByFactor(1.0 / WheelZoomFactor), _zoom <= MinZoom + 0.001));
        menu.Items.Add(MenuItem("原始比例 (100%)", (_, _) => ResetZoom(), Math.Abs(_zoom - 1.0) < 0.001));
        if (_isScrollable)
        {
            menu.Items.Add(MenuItem("适应窗口宽度", (_, _) => FitScrollableWidth()));
        }
        menu.Items.Add(MenuItem(_shadowEnabled ? "关闭阴影" : "打开阴影", (_, _) => ToggleShadow()));
        menu.Items.Add(new Separator());
        menu.Items.Add(MenuItem("关闭贴图", (_, _) => Close()));
        return menu;
    }

    private static MenuItem MenuItem(string header, RoutedEventHandler handler, bool disabled = false)
    {
        var item = new MenuItem
        {
            Header = header,
            IsEnabled = !disabled
        };
        item.Click += handler;
        return item;
    }

    private static BitmapSource LoadImage(byte[] pngBytes)
    {
        using var stream = new MemoryStream(pngBytes);
        var image = new BitmapImage();
        image.BeginInit();
        image.CacheOption = BitmapCacheOption.OnLoad;
        image.StreamSource = stream;
        image.EndInit();
        image.Freeze();
        return image;
    }

    private void HandleLeftButtonDown(object sender, MouseButtonEventArgs eventArgs)
    {
        Focus();
        // Let scrollbar clicks/drags work normally on scrollable long pins.
        if (_isScrollable && IsInsideScrollBar(eventArgs.OriginalSource as DependencyObject))
        {
            return;
        }
        if (eventArgs.ClickCount >= 2)
        {
            eventArgs.Handled = true;
            Close();
            return;
        }
        try
        {
            DragMove();
        }
        catch
        {
            // DragMove can throw when Windows has already ended the button drag.
        }
    }

    private static bool IsInsideScrollBar(DependencyObject? source)
    {
        while (source != null)
        {
            if (source is ScrollBar)
            {
                return true;
            }
            source = VisualTreeHelper.GetParent(source);
        }
        return false;
    }

    private void HandleMouseWheel(object sender, MouseWheelEventArgs eventArgs)
    {
        eventArgs.Handled = true;
        var ctrl = (Keyboard.Modifiers & ModifierKeys.Control) == ModifierKeys.Control;
        if (_isScrollable && _scrollViewer != null && !ctrl)
        {
            var nextOffset = _scrollViewer.VerticalOffset - eventArgs.Delta * 0.75;
            _scrollViewer.ScrollToVerticalOffset(Math.Clamp(nextOffset, 0, _scrollViewer.ScrollableHeight));
            return;
        }

        var factor = eventArgs.Delta > 0 ? WheelZoomFactor : 1.0 / WheelZoomFactor;
        var cursorScreen = NativeMethods.CursorPos();
        ZoomByFactor(factor, cursorScreen);
    }

    private void HandleKeyDown(object sender, KeyEventArgs eventArgs)
    {
        if (eventArgs.Key == Key.Escape)
        {
            eventArgs.Handled = true;
            Close();
            return;
        }
        if (eventArgs.Key == Key.D0 && (Keyboard.Modifiers & ModifierKeys.Control) == ModifierKeys.Control)
        {
            eventArgs.Handled = true;
            ResetZoom();
        }
    }

    private void CopyImage()
    {
        try
        {
            NativeClipboard.WritePngWithRetry(_pngBytes);
            ShowFeedback("图片已复制");
        }
        catch
        {
            ShowFeedback("复制失败");
        }
    }

    private async Task RecognizeOcrAsync()
    {
        try
        {
            ShowFeedback("OCR 中");
            var response = await PinActionClient.SendAsync(_callbackPipeName, new PinActionRequest
            {
                Action = "ocr_text",
                NativePinId = _nativePinId,
                ImagePath = EnsureTempImagePath()
            });
            if (!response.Ok)
            {
                ShowFeedback(string.IsNullOrWhiteSpace(response.Message) ? "OCR 识别失败" : response.Message);
                return;
            }
            _ocrText = response.Text.Trim();
            if (_ocrText.Length == 0)
            {
                ShowFeedback("未识别到文字");
                return;
            }
            Clipboard.SetText(_ocrText);
            ShowFeedback("OCR 文本已复制");
        }
        catch
        {
            ShowFeedback("OCR 识别失败");
        }
    }

    private void CopyOcrText()
    {
        if (string.IsNullOrWhiteSpace(_ocrText))
        {
            ShowFeedback("没有可复制的 OCR 文本");
            return;
        }
        try
        {
            Clipboard.SetText(_ocrText);
            ShowFeedback("OCR 文本已复制");
        }
        catch
        {
            ShowFeedback("复制失败");
        }
    }

    private string EnsureTempImagePath()
    {
        if (_tempImagePath.Length > 0 && File.Exists(_tempImagePath))
        {
            return _tempImagePath;
        }
        _tempImagePath = Path.Combine(Path.GetTempPath(), "fancun-native-pin-" + _nativePinId + ".png");
        File.WriteAllBytes(_tempImagePath, _pngBytes);
        return _tempImagePath;
    }

    private void DeleteTempImage()
    {
        if (_tempImagePath.Length == 0)
        {
            return;
        }
        try
        {
            File.Delete(_tempImagePath);
        }
        catch
        {
            // Temporary OCR image cleanup is best-effort.
        }
    }

    private void ZoomByFactor(double factor, NativeMethods.POINT? anchorScreen = null)
    {
        SetZoom(Math.Clamp(_zoom * factor, MinZoom, MaxZoom), anchorScreen);
    }

    private void ResetZoom()
    {
        SetZoom(1.0);
    }

    private void FitScrollableWidth()
    {
        if (!_isScrollable || _scrollViewer == null) return;
        var availW = Math.Max(64, _scrollViewer.ViewportWidth * _scaleX);
        SetZoom(Math.Clamp(availW / Math.Max(1, _baseWidth), MinZoom, MaxZoom));
    }

    private void ToggleShadow()
    {
        var rect = NativeMethods.WindowRect(this);
        var oldPad = CurrentShadowPadding();
        var contentW = Math.Max(1, rect.Width - oldPad * 2);
        var contentH = Math.Max(1, rect.Height - oldPad * 2);
        var imageX = rect.X + oldPad;
        var imageY = rect.Y + oldPad;
        _shadowEnabled = !_shadowEnabled;
        ApplyShadowState();
        PlaceWindowSizeAndOrigin(imageX, imageY, contentW, contentH);
    }

    private void ApplyShadowState()
    {
        var padding = CurrentShadowPadding();
        _imageFrame.Margin = new Thickness(
            padding / _scaleX,
            padding / _scaleY,
            padding / _scaleX,
            padding / _scaleY);
        _imageFrame.Effect = _shadowEnabled ? NativeVisuals.Shadow(62, 18, 4) : null;
    }

    private void UpdateScrollableImageSize()
    {
        _imageView.Width = Math.Max(1, (_baseWidth * _zoom) / _scaleX);
        _imageView.Height = Math.Max(1, (_baseHeight * _zoom) / _scaleY);
    }

    private void SetZoom(double targetZoom, NativeMethods.POINT? anchorScreen = null)
    {
        if (Math.Abs(targetZoom - _zoom) < 0.001)
        {
            return;
        }

        var oldZoom = _zoom;
        _zoom = targetZoom;

        if (_isScrollable && _scrollViewer != null)
        {
            var ratio = _zoom / Math.Max(0.001, oldZoom);
            var viewCenterY = _scrollViewer.VerticalOffset + _scrollViewer.ViewportHeight / 2.0;
            var viewCenterX = _scrollViewer.HorizontalOffset + _scrollViewer.ViewportWidth / 2.0;
            UpdateScrollableImageSize();
            _scrollViewer.UpdateLayout();
            _scrollViewer.ScrollToVerticalOffset(Math.Max(0, viewCenterY * ratio - _scrollViewer.ViewportHeight / 2.0));
            _scrollViewer.ScrollToHorizontalOffset(Math.Max(0, viewCenterX * ratio - _scrollViewer.ViewportWidth / 2.0));
            ShowFeedback($"{Math.Round(_zoom * 100)}%");
            return;
        }

        // Normal pin: zoom smoothly around the cursor position while keeping aspect ratio locked.
        var rect = NativeMethods.WindowRect(this);
        var pad = CurrentShadowPadding();
        var oldContentX = rect.X + pad;
        var oldContentY = rect.Y + pad;
        var oldContentW = Math.Max(1, rect.Width - pad * 2);
        var oldContentH = Math.Max(1, rect.Height - pad * 2);

        var maxW = Math.Max(_viewportWidth, _monitorBounds.Width * 2);
        var maxH = Math.Max(_viewportHeight, _monitorBounds.Height * 2);
        var newContentW = Math.Clamp((int)Math.Round(_viewportWidth * _zoom), 48, maxW);
        var newContentH = Math.Clamp((int)Math.Round(_viewportHeight * _zoom), 48, maxH);

        // Preserve exact aspect ratio if either side hit clamp bounds.
        var effectiveScale = Math.Min((double)newContentW / _viewportWidth, (double)newContentH / _viewportHeight);
        newContentW = Math.Max(1, (int)Math.Round(_viewportWidth * effectiveScale));
        newContentH = Math.Max(1, (int)Math.Round(_viewportHeight * effectiveScale));
        _zoom = effectiveScale;

        int newContentX;
        int newContentY;
        if (anchorScreen.HasValue)
        {
            var relX = Math.Clamp((double)(anchorScreen.Value.X - oldContentX) / oldContentW, 0.0, 1.0);
            var relY = Math.Clamp((double)(anchorScreen.Value.Y - oldContentY) / oldContentH, 0.0, 1.0);
            newContentX = (int)Math.Round(anchorScreen.Value.X - relX * newContentW);
            newContentY = (int)Math.Round(anchorScreen.Value.Y - relY * newContentH);
        }
        else
        {
            newContentX = oldContentX + (oldContentW - newContentW) / 2;
            newContentY = oldContentY + (oldContentH - newContentH) / 2;
        }

        PlaceWindowSizeAndOrigin(newContentX, newContentY, newContentW, newContentH);
        ShowFeedback($"{Math.Round(_zoom * 100)}%");
    }

    private void PlaceWindowSizeAndOrigin(int contentX, int contentY, int contentW, int contentH)
    {
        var padding = CurrentShadowPadding();
        var winX = contentX - padding;
        var winY = contentY - padding;
        var winW = Math.Max(1, contentW) + padding * 2;
        var winH = Math.Max(1, contentH) + padding * 2;
        Width = Math.Max(1, winW / _scaleX);
        Height = Math.Max(1, winH / _scaleY);
        Left = winX / _scaleX;
        Top = winY / _scaleY;
        NativeMethods.PlaceWindowInPhysicalPixels(this, winX, winY, winW, winH);
    }

    private int CurrentShadowPadding()
    {
        return _shadowEnabled ? ShadowPadding : 0;
    }

    private static Int32Rect FindMonitorBounds(int x, int y)
    {
        var monitors = NativeMethods.MonitorBounds();
        foreach (var m in monitors)
        {
            if (x >= m.X && x < m.X + m.Width && y >= m.Y && y < m.Y + m.Height)
            {
                return m;
            }
        }
        return monitors.Count > 0 ? monitors[0] : new Int32Rect(0, 0, 1920, 1080);
    }

    private void ShowFeedback(string text)
    {
        _feedbackText.Text = text;
        _feedback.Visibility = Visibility.Visible;
        _feedbackTimer.Stop();
        _feedbackTimer.Start();
    }
}
