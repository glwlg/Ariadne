//go:build windows

package setupstub

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// Client area in 96-DPI logical pixels (scaled dynamically via GetDpiForWindow).
	installerClientWidth  = 820
	installerClientHeight = 540
	installerSidebarWidth = 244
	installerFooterHeight = 68

	installerPageWelcome    = 0
	installerPageOptions    = 1
	installerPageInstalling = 2
	installerPageComplete   = 3
	installerPageAgreement  = 4
	installerPageError      = 5

	installerIDBack          = 1001
	installerIDNext          = 1002
	installerIDCancel        = 1003
	installerIDBrowse        = 1004
	installerIDPath          = 1005
	installerIDDesktop       = 1007
	installerIDAutostart     = 1008
	installerIDLaunch        = 1009
	installerIDAgreement     = 1010
	installerIDIndexSvc      = 1011
	installerIDViewAgreement = 1012
	installerIDChangeDir     = 1013
	installerIDCustomize     = 1014
	installerIDAcceptAgree   = 1015
	installerIDLaunchDone    = 1016

	installerWMClose           = 0x0010
	installerWMDestroy         = 0x0002
	installerWMPaint           = 0x000F
	installerWMEraseBkgnd      = 0x0014
	installerWMSetCursor       = 0x0020
	installerWMDrawItem        = 0x002B
	installerWMCommand         = 0x0111
	installerWMTimer           = 0x0113
	installerWMSetFont         = 0x0030
	installerWMSetIcon         = 0x0080
	installerWMColorEdit       = 0x0133
	installerWMColorButton     = 0x0135
	installerWMColorStatic     = 0x0138
	installerWMMouseMove       = 0x0200
	installerWMMouseLeave      = 0x02A3
	installerWMDPIChanged      = 0x02E0
	installerWMInstallComplete = 0x8001 // WM_APP + 1

	installerTimerProgress = 1

	installerBMGetCheck        = 0x00F0
	installerBMSetCheck        = 0x00F1
	installerBSTChecked        = 1
	installerIconSmall         = 0
	installerIconBig           = 1
	installerImageIcon         = 1
	installerTransparentBkMode = 1
	installerOpaqueBkMode      = 2

	installerWSOverlapped   = 0x00000000
	installerWSCaption      = 0x00C00000
	installerWSSysMenu      = 0x00080000
	installerWSMinimizeBox  = 0x00020000
	installerWSClipChildren = 0x02000000
	installerWSChild        = 0x40000000
	installerWSVisible      = 0x10000000
	installerWSTabStop      = 0x00010000
	installerWSVScroll      = 0x00200000
	installerESAutoHScroll  = 0x0080
	installerESMultiline    = 0x0004
	installerESAutoVScroll  = 0x0040
	installerESReadOnly     = 0x0800
	installerBSAutoCheckbox = 0x00000003
	installerBSOwnerDraw    = 0x0000000B

	installerODSSelected = 0x0001
	installerODSDisabled = 0x0004
	installerODSFocus    = 0x0010

	installerDTLeft         = 0x00000000
	installerDTCenter       = 0x00000001
	installerDTVCenter      = 0x00000004
	installerDTWordBreak    = 0x00000010
	installerDTSingleLine   = 0x00000020
	installerDTNoPrefix     = 0x00000800
	installerDTPathEllipsis = 0x00004000
	installerDTEndEllipsis  = 0x00008000

	installerSWHide          = 0
	installerSWShow          = 5
	installerCWUseDefault    = uintptr(0x80000000)
	installerIDCursorArrow   = 32512
	installerIDCursorHand    = 32649
	installerIDIApplication  = 32512
	installerBIFReturnFSDirs = 0x00000001
	installerBIFNewUI        = 0x00000040
	installerCoInitApartment = 0x2
	installerCoInitOK        = 0
	installerCoInitSFalse    = 1

	installerTMELeave      = 0x00000002
	installerGWLPWndProc   = ^uintptr(3) // -4
	installerPSSolid       = 0
	installerDI_NORMAL     = 0x0003
	installerDwmBorder     = 34
	installerDwmCaption    = 35
	installerDwmText       = 36
	installerSWPNoZOrder   = 0x0004
	installerSWPNoActivate = 0x0010
)

type installerButtonKind int

const (
	btnKindSecondary installerButtonKind = iota
	btnKindPrimary
	btnKindGhost
)

func rgbColor(r, g, b byte) uint32 {
	return uint32(r) | uint32(g)<<8 | uint32(b)<<16
}

// Warm craft palette aligned with 方寸工作文档 & Fancun desktop aesthetics.
var (
	colCanvas      = rgbColor(0xFA, 0xF8, 0xF4)
	colSidebar     = rgbColor(0xF2, 0xEC, 0xE2)
	colCard        = rgbColor(0xFF, 0xFF, 0xFF)
	colCardTint    = rgbColor(0xF7, 0xF2, 0xEA)
	colBorder      = rgbColor(0xE4, 0xDC, 0xCE)
	colBorderSoft  = rgbColor(0xEC, 0xE5, 0xD8)
	colTextPrimary = rgbColor(0x23, 0x1F, 0x1A)
	colTextBody    = rgbColor(0x4E, 0x47, 0x3F)
	colTextMuted   = rgbColor(0x7D, 0x74, 0x69)
	colAccent      = rgbColor(0xB8, 0x64, 0x17)
	colAccentHover = rgbColor(0xA1, 0x55, 0x11)
	colAccentPress = rgbColor(0x88, 0x46, 0x0C)
	colAccentSoft  = rgbColor(0xF7, 0xEA, 0xD8)
	colAccentText  = rgbColor(0x94, 0x4D, 0x0E)
	colSuccess     = rgbColor(0x1F, 0x7A, 0x52)
	colSuccessSoft = rgbColor(0xE6, 0xF4, 0xEC)
	colError       = rgbColor(0xC0, 0x39, 0x2B)
	colErrorSoft   = rgbColor(0xFD, 0xEC, 0xEA)
	colBtnSecBg    = rgbColor(0xFF, 0xFF, 0xFF)
	colBtnSecHover = rgbColor(0xF5, 0xF0, 0xE7)
	colBtnSecPress = rgbColor(0xEB, 0xE3, 0xD6)
	colBtnDisabled = rgbColor(0xED, 0xE8, 0xDF)
	colDisabledTxt = rgbColor(0xA8, 0x9F, 0x93)
)

type installerPoint struct {
	X int32
	Y int32
}

type installerRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type installerMsg struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   installerPoint
}

type installerWndClassEx struct {
	Size        uint32
	Style       uint32
	WndProc     uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    windows.Handle
	Icon        windows.Handle
	Cursor      windows.Handle
	Background  windows.Handle
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   windows.Handle
}

type installerBrowseInfo struct {
	Owner       windows.Handle
	Root        uintptr
	DisplayName *uint16
	Title       *uint16
	Flags       uint32
	Callback    uintptr
	Param       uintptr
	Image       int32
}

type installerLogFont struct {
	Height         int32
	Width          int32
	Escapement     int32
	Orientation    int32
	Weight         int32
	Italic         byte
	Underline      byte
	StrikeOut      byte
	CharSet        byte
	OutPrecision   byte
	ClipPrecision  byte
	Quality        byte
	PitchAndFamily byte
	FaceName       [32]uint16
}

type installerPaintStruct struct {
	HDC         uintptr
	Erase       int32
	Paint       installerRect
	Restore     int32
	IncUpdate   int32
	RGBReserved [32]byte
}

type installerDrawItemStruct struct {
	CtlType    uint32
	CtlID      uint32
	ItemID     uint32
	ItemAction uint32
	ItemState  uint32
	HwndItem   windows.Handle
	HDC        uintptr
	RcItem     installerRect
	ItemData   uintptr
}

type installerTrackMouseEvent struct {
	Size      uint32
	Flags     uint32
	HwndTrack windows.Handle
	HoverTime uint32
}

type interactiveInstallSelection struct {
	InstallDir               string
	CreateDesktopShortcut    bool
	InstallFileSearchService bool
	AutoStart                bool
	LaunchAfterInstall       bool
}

func (selection interactiveInstallSelection) args() []string {
	args := []string{"-InstallDir", selection.InstallDir}
	if !selection.CreateDesktopShortcut {
		args = append(args, "--no-desktop-shortcut")
	}
	if selection.AutoStart {
		args = append(args, "--autostart")
	} else {
		args = append(args, "--no-autostart")
	}
	if selection.InstallFileSearchService {
		args = append(args, "--install-file-search-service")
	} else {
		args = append(args, "--no-file-search-service")
	}
	if selection.LaunchAfterInstall {
		args = append(args, "--launch-after-install")
	}
	return args
}

func (selection interactiveInstallSelection) installOnlyArgs() []string {
	copied := selection
	copied.LaunchAfterInstall = false
	return copied.args()
}

type installerButtonMeta struct {
	kind  installerButtonKind
	label string
}

type installerWindow struct {
	payload                  []byte
	options                  Options
	productName              string
	displayName              string
	version                  string
	disableFileSearchService bool

	hwnd      windows.Handle
	instance  windows.Handle
	appIcon   windows.Handle
	handCur   windows.Handle
	dpi       uint32
	animTick  int
	agreed    bool
	page      int
	draft     interactiveInstallSelection
	cancelled bool
	err       error

	installMu     sync.Mutex
	installResult Result
	installErr    error

	fontHero    uintptr
	fontBrand   uintptr
	fontSection uintptr
	fontBody    uintptr
	fontBodyB   uintptr
	fontSmall   uintptr
	fontBadge   uintptr
	fontPath    uintptr

	brushCanvas   windows.Handle
	brushSidebar  windows.Handle
	brushCard     windows.Handle
	brushCardTint windows.Handle

	pageControls   []windows.Handle
	controlText    map[windows.Handle]uint32
	controlBrushes map[windows.Handle]windows.Handle
	controlBgColor map[windows.Handle]uint32
	btnMeta        map[windows.Handle]installerButtonMeta
	btnOrigProc    map[windows.Handle]uintptr
	hoveredBtn     windows.Handle
	btnTracking    map[windows.Handle]bool

	pathEdit    windows.Handle
	desktop     windows.Handle
	autostart   windows.Handle
	launch      windows.Handle
	launchDone  windows.Handle
	indexSvc    windows.Handle
	agreement   windows.Handle
	primaryBtn  windows.Handle
	agreeEdit   windows.Handle
	errorEdit   windows.Handle
}

var activeInstallerWindow *installerWindow

var (
	kernel32SetupStubUI = windows.NewLazySystemDLL("kernel32.dll")
	gdi32SetupStubUI    = windows.NewLazySystemDLL("gdi32.dll")
	ole32SetupStubUI    = windows.NewLazySystemDLL("ole32.dll")
	dwmapiSetupStubUI   = windows.NewLazySystemDLL("dwmapi.dll")

	procGetModuleHandleSetupStubUI     = kernel32SetupStubUI.NewProc("GetModuleHandleW")
	procRegisterClassExSetupStubUI     = user32SetupStub.NewProc("RegisterClassExW")
	procCreateWindowExSetupStubUI      = user32SetupStub.NewProc("CreateWindowExW")
	procDefWindowProcSetupStubUI       = user32SetupStub.NewProc("DefWindowProcW")
	procCallWindowProcSetupStubUI      = user32SetupStub.NewProc("CallWindowProcW")
	procSetWindowLongPtrSetupStubUI    = user32SetupStub.NewProc("SetWindowLongPtrW")
	procShowWindowSetupStubUI          = user32SetupStub.NewProc("ShowWindow")
	procUpdateWindowSetupStubUI        = user32SetupStub.NewProc("UpdateWindow")
	procInvalidateRectSetupStubUI      = user32SetupStub.NewProc("InvalidateRect")
	procBeginPaintSetupStubUI          = user32SetupStub.NewProc("BeginPaint")
	procEndPaintSetupStubUI            = user32SetupStub.NewProc("EndPaint")
	procFillRectSetupStubUI            = user32SetupStub.NewProc("FillRect")
	procDrawTextSetupStubUI            = user32SetupStub.NewProc("DrawTextW")
	procDrawIconExSetupStubUI          = user32SetupStub.NewProc("DrawIconEx")
	procGetClientRectSetupStubUI       = user32SetupStub.NewProc("GetClientRect")
	procAdjustWindowRectExSetupStubUI  = user32SetupStub.NewProc("AdjustWindowRectEx")
	procSetWindowPosSetupStubUI        = user32SetupStub.NewProc("SetWindowPos")
	procGetDpiForWindowSetupStubUI     = user32SetupStub.NewProc("GetDpiForWindow")
	procGetMessageSetupStubUI          = user32SetupStub.NewProc("GetMessageW")
	procTranslateMessageSetupStubUI    = user32SetupStub.NewProc("TranslateMessage")
	procDispatchMessageSetupStubUI     = user32SetupStub.NewProc("DispatchMessageW")
	procPostMessageSetupStubUI         = user32SetupStub.NewProc("PostMessageW")
	procPostQuitMessageSetupStubUI     = user32SetupStub.NewProc("PostQuitMessage")
	procDestroyWindowSetupStubUI       = user32SetupStub.NewProc("DestroyWindow")
	procSendMessageSetupStubUI         = user32SetupStub.NewProc("SendMessageW")
	procLoadCursorSetupStubUI          = user32SetupStub.NewProc("LoadCursorW")
	procSetCursorSetupStubUI           = user32SetupStub.NewProc("SetCursor")
	procLoadImageSetupStubUI           = user32SetupStub.NewProc("LoadImageW")
	procLoadIconSetupStubUI            = user32SetupStub.NewProc("LoadIconW")
	procDestroyIconSetupStubUI         = user32SetupStub.NewProc("DestroyIcon")
	procGetSystemMetricsSetupStubUI    = user32SetupStub.NewProc("GetSystemMetrics")
	procSetWindowTextSetupStubUI       = user32SetupStub.NewProc("SetWindowTextW")
	procGetWindowTextSetupStubUI       = user32SetupStub.NewProc("GetWindowTextW")
	procGetWindowTextLenSetupStubUI    = user32SetupStub.NewProc("GetWindowTextLengthW")
	procIsDialogMessageSetupStubUI     = user32SetupStub.NewProc("IsDialogMessageW")
	procEnableWindowSetupStubUI        = user32SetupStub.NewProc("EnableWindow")
	procIsWindowEnabledSetupStubUI     = user32SetupStub.NewProc("IsWindowEnabled")
	procSetTimerSetupStubUI            = user32SetupStub.NewProc("SetTimer")
	procKillTimerSetupStubUI           = user32SetupStub.NewProc("KillTimer")
	procTrackMouseEventSetupStubUI     = user32SetupStub.NewProc("TrackMouseEvent")

	procSetBkModeSetupStubUI          = gdi32SetupStubUI.NewProc("SetBkMode")
	procSetBkColorSetupStubUI         = gdi32SetupStubUI.NewProc("SetBkColor")
	procSetTextColorSetupStubUI       = gdi32SetupStubUI.NewProc("SetTextColor")
	procCreateSolidBrushSetupStubUI   = gdi32SetupStubUI.NewProc("CreateSolidBrush")
	procCreatePenSetupStubUI          = gdi32SetupStubUI.NewProc("CreatePen")
	procCreateFontIndirectSetupStubUI = gdi32SetupStubUI.NewProc("CreateFontIndirectW")
	procSelectObjectSetupStubUI       = gdi32SetupStubUI.NewProc("SelectObject")
	procDeleteObjectSetupStubUI       = gdi32SetupStubUI.NewProc("DeleteObject")
	procCreateCompatibleDCSetupStubUI = gdi32SetupStubUI.NewProc("CreateCompatibleDC")
	procDeleteDCSetupStubUI           = gdi32SetupStubUI.NewProc("DeleteDC")
	procCreateCompatibleBmpSetupStub  = gdi32SetupStubUI.NewProc("CreateCompatibleBitmap")
	procBitBltSetupStubUI             = gdi32SetupStubUI.NewProc("BitBlt")
	procRoundRectSetupStubUI          = gdi32SetupStubUI.NewProc("RoundRect")
	procEllipseSetupStubUI            = gdi32SetupStubUI.NewProc("Ellipse")
	procMoveToExSetupStubUI           = gdi32SetupStubUI.NewProc("MoveToEx")
	procLineToSetupStubUI             = gdi32SetupStubUI.NewProc("LineTo")

	procCoInitializeExSetupStubUI      = ole32SetupStubUI.NewProc("CoInitializeEx")
	procCoUninitializeSetupStubUI      = ole32SetupStubUI.NewProc("CoUninitialize")
	procCoTaskMemFreeSetupStubUI       = ole32SetupStubUI.NewProc("CoTaskMemFree")
	procSHBrowseForFolderSetupStubUI   = shell32SetupStub.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListSetupStubUI = shell32SetupStub.NewProc("SHGetPathFromIDListW")
	procDwmSetWindowAttrSetupStubUI    = dwmapiSetupStubUI.NewProc("DwmSetWindowAttribute")

	installerWindowProcCallback = windows.NewCallback(installerWindowProc)
	installerButtonProcCallback = windows.NewCallback(installerButtonProc)
)

func RunInteractive(payload []byte, options Options) (Result, error) {
	if options.ProductName == "" {
		options.ProductName = "Fancun"
	}
	if options.Version == "" {
		options.Version = "dev"
	}
	return runInstallerWizard(payload, options)
}

func initialInteractiveSelection(options Options) interactiveInstallSelection {
	selection := interactiveInstallSelection{
		InstallDir:               defaultInstallDir(options.ProductName),
		CreateDesktopShortcut:    true,
		InstallFileSearchService: !options.DisableFileSearchService,
		AutoStart:                true,
		LaunchAfterInstall:       true,
	}
	updateDir := strings.TrimSpace(options.UpdateDir)
	if updateDir == "" {
		return selection
	}
	absolute, err := filepath.Abs(updateDir)
	if err != nil {
		return selection
	}
	if info, err := os.Stat(filepath.Join(absolute, strings.ToLower(options.ProductName)+".exe")); err != nil || info.IsDir() {
		return selection
	}
	receipt := readReceipt(filepath.Join(absolute, "install_receipt.json"))
	if receipt.ProductName != "" && !strings.EqualFold(receipt.ProductName, options.ProductName) {
		return selection
	}
	selection.InstallDir = absolute
	if receipt.InstallOptions != nil {
		selection.CreateDesktopShortcut = receipt.InstallOptions.CreateDesktopShortcut
		selection.InstallFileSearchService = !options.DisableFileSearchService && receipt.InstallOptions.InstallFileSearchService
		selection.AutoStart = receipt.InstallOptions.AutoStart
		return selection
	}
	if receipt.Version != "" {
		selection.CreateDesktopShortcut = receiptListsShortcut(receipt, filepath.Join(defaultDesktopDir(), options.effectiveDisplayName()+".lnk")) ||
			receiptListsShortcut(receipt, filepath.Join(defaultDesktopDir(), options.ProductName+".lnk"))
	}
	return selection
}

func receiptListsShortcut(receipt installReceipt, path string) bool {
	for _, shortcut := range receipt.Shortcuts {
		if strings.EqualFold(filepath.Clean(shortcut), filepath.Clean(path)) {
			return true
		}
	}
	return false
}

func installerFeatureHighlights(disableFileSearchService bool) []string {
	if disableFileSearchService {
		return []string{
			"多格式工作文档一站式预览、全文检索与大纲导航",
			"全局脱敏词典 + 本地 AI 脱敏，原文件与回写安全可控",
			"支持国际与国内主流 AI Agent 一键接入 MCP 与 Skill",
		}
	}
	return []string{
		"统一桌面入口：快速启动器、文件搜索、截图与剪贴板历史",
		"内置工作文档工作台、记事本、看图、磁盘雷达与 API 工具",
		"自动创建开始菜单与卸载入口，升级时无损保留用户数据",
	}
}

func installerSubtitle(disableFileSearchService bool) string {
	if disableFileSearchService {
		return "本地优先的工作文档管理、双向自动脱敏与主流 AI Agent MCP 接入工作台。"
	}
	return "本地优先的桌面效率中心，聚合快速启动、文件搜索与多款原生桌面工具。"
}

func installerAgreementContent(displayName string, productName string) string {
	return strings.Join([]string{
		displayName + " 用户许可协议",
		"",
		"1. 本地优先存储：" + displayName + " 的配置、索引、脱敏词典与快照数据默认保存在当前用户目录（%APPDATA%\\" + productName + "），不强制上传云端。",
		"",
		"2. 脱敏与 AI 接入：文档索引、规则与本地模型脱敏均在本机执行；开启局域网 MCP 或接入外部 AI Agent 时，请确认符合你所在组织的安全合规要求。",
		"",
		"3. 独立隔离与升级：升级或卸载默认保留你的用户数据；你可以随时通过「开始菜单 → 卸载」移除应用程序。",
		"",
		"4. 知识产权：除已明确开源或授权部分外，未经许可请勿擅自篡改或用于违规分发。",
		"",
		"5. 点击「立即安装」或「开始安装」即表示你已阅读并同意本协议。",
	}, "\r\n")
}

func runInstallerWizard(payload []byte, options Options) (Result, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	comInitialized := initializeInstallerCOM()
	if comInitialized {
		defer procCoUninitializeSetupStubUI.Call()
	}

	window := &installerWindow{
		payload:                  payload,
		options:                  options,
		productName:              options.ProductName,
		displayName:              options.effectiveDisplayName(),
		version:                  options.Version,
		disableFileSearchService: options.DisableFileSearchService,
		dpi:                      96,
		agreed:                   true,
		draft:                    initialInteractiveSelection(options),
		cancelled:                true,
		controlText:              map[windows.Handle]uint32{},
		controlBrushes:           map[windows.Handle]windows.Handle{},
		controlBgColor:           map[windows.Handle]uint32{},
		btnMeta:                  map[windows.Handle]installerButtonMeta{},
		btnOrigProc:              map[windows.Handle]uintptr{},
		btnTracking:              map[windows.Handle]bool{},
	}
	activeInstallerWindow = window
	defer func() {
		activeInstallerWindow = nil
		window.cleanupTheme()
	}()

	if err := window.create(); err != nil {
		return Result{}, err
	}

	var msg installerMsg
	for {
		ret, _, err := procGetMessageSetupStubUI.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) == -1 {
			return Result{}, installerWin32Error("read installer message", err)
		}
		if ret == 0 {
			break
		}
		if window.hwnd != 0 {
			handled, _, _ := procIsDialogMessageSetupStubUI.Call(uintptr(window.hwnd), uintptr(unsafe.Pointer(&msg)))
			if handled != 0 {
				continue
			}
		}
		procTranslateMessageSetupStubUI.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageSetupStubUI.Call(uintptr(unsafe.Pointer(&msg)))
	}

	if window.err != nil {
		return Result{}, window.err
	}
	if window.cancelled {
		return Result{Action: ActionCancelled, UIHandled: true}, nil
	}
	window.installMu.Lock()
	res := window.installResult
	instErr := window.installErr
	window.installMu.Unlock()
	if instErr != nil {
		return Result{Action: ActionCancelled, UIHandled: true}, nil
	}
	res.UIHandled = true
	return res, nil
}

func (w *installerWindow) s(px int32) int32 {
	dpi := int32(w.dpi)
	if dpi <= 0 {
		dpi = 96
	}
	return (px*dpi + 48) / 96
}

func (w *installerWindow) create() error {
	instance, _, err := procGetModuleHandleSetupStubUI.Call(0)
	if instance == 0 {
		return installerWin32Error("get installer module handle", err)
	}
	w.instance = windows.Handle(instance)
	w.brushCanvas = createBrush(colCanvas)
	w.brushSidebar = createBrush(colSidebar)
	w.brushCard = createBrush(colCard)
	w.brushCardTint = createBrush(colCardTint)

	className, err := windows.UTF16PtrFromString("FancunSetupWizardWindowV2")
	if err != nil {
		return err
	}
	arrowCur, _, _ := procLoadCursorSetupStubUI.Call(0, installerIDCursorArrow)
	handCur, _, _ := procLoadCursorSetupStubUI.Call(0, installerIDCursorHand)
	w.handCur = windows.Handle(handCur)

	bigIcon := loadInstallerIcon(w.instance, 48)
	smallIcon := loadInstallerIcon(w.instance, 16)
	wndClass := installerWndClassEx{
		Size:       uint32(unsafe.Sizeof(installerWndClassEx{})),
		WndProc:    installerWindowProcCallback,
		Instance:   w.instance,
		Icon:       bigIcon,
		Cursor:     windows.Handle(arrowCur),
		Background: w.brushCanvas,
		ClassName:  className,
		SmallIcon:  smallIcon,
	}
	if ret, _, registerErr := procRegisterClassExSetupStubUI.Call(uintptr(unsafe.Pointer(&wndClass))); ret == 0 && !isClassAlreadyRegistered(registerErr) {
		return installerWin32Error("register installer window", registerErr)
	}

	title, err := windows.UTF16PtrFromString(w.displayName + " 安装向导")
	if err != nil {
		return err
	}
	style := uint32(installerWSOverlapped | installerWSCaption | installerWSSysMenu | installerWSMinimizeBox | installerWSClipChildren)
	hwnd, _, createErr := procCreateWindowExSetupStubUI.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		uintptr(style),
		installerCWUseDefault,
		installerCWUseDefault,
		installerClientWidth,
		installerClientHeight,
		0,
		0,
		uintptr(w.instance),
		0,
	)
	if hwnd == 0 {
		return installerWin32Error("create installer window", createErr)
	}
	w.hwnd = windows.Handle(hwnd)
	w.dpi = queryWindowDPI(w.hwnd)
	w.initFontsAndIcons()
	w.applyDWMTitleBar()

	// Size window so client area matches exact scaled DIPs and center on primary monitor.
	rc := installerRect{Left: 0, Top: 0, Right: w.s(installerClientWidth), Bottom: w.s(installerClientHeight)}
	procAdjustWindowRectExSetupStubUI.Call(uintptr(unsafe.Pointer(&rc)), uintptr(style), 0, 0)
	winW := rc.Right - rc.Left
	winH := rc.Bottom - rc.Top
	screenW, _, _ := procGetSystemMetricsSetupStubUI.Call(0)
	screenH, _, _ := procGetSystemMetricsSetupStubUI.Call(1)
	x := (int32(screenW) - winW) / 2
	y := (int32(screenH) - winH) / 2
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	procSetWindowPosSetupStubUI.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(winW), uintptr(winH), installerSWPNoZOrder)

	procSendMessageSetupStubUI.Call(hwnd, installerWMSetIcon, installerIconBig, uintptr(bigIcon))
	procSendMessageSetupStubUI.Call(hwnd, installerWMSetIcon, installerIconSmall, uintptr(smallIcon))

	w.render()
	procShowWindowSetupStubUI.Call(hwnd, installerSWShow)
	procUpdateWindowSetupStubUI.Call(hwnd)
	return nil
}

func (w *installerWindow) initFontsAndIcons() {
	w.deleteFontsAndIcons()
	w.fontHero = createFont("Microsoft YaHei UI", -w.s(24), 700)
	w.fontBrand = createFont("Microsoft YaHei UI", -w.s(16), 700)
	w.fontSection = createFont("Microsoft YaHei UI", -w.s(14), 600)
	w.fontBody = createFont("Microsoft YaHei UI", -w.s(13), 400)
	w.fontBodyB = createFont("Microsoft YaHei UI", -w.s(13), 600)
	w.fontSmall = createFont("Microsoft YaHei UI", -w.s(12), 400)
	w.fontBadge = createFont("Microsoft YaHei UI", -w.s(11), 600)
	w.fontPath = createFont("Microsoft YaHei UI", -w.s(12), 400)
	w.appIcon = loadInstallerIcon(w.instance, w.s(32))
}

func (w *installerWindow) deleteFontsAndIcons() {
	for _, f := range []*uintptr{&w.fontHero, &w.fontBrand, &w.fontSection, &w.fontBody, &w.fontBodyB, &w.fontSmall, &w.fontBadge, &w.fontPath} {
		if *f != 0 {
			procDeleteObjectSetupStubUI.Call(*f)
			*f = 0
		}
	}
	if w.appIcon != 0 {
		procDestroyIconSetupStubUI.Call(uintptr(w.appIcon))
		w.appIcon = 0
	}
}

func (w *installerWindow) cleanupTheme() {
	w.deleteFontsAndIcons()
	for _, b := range []*windows.Handle{&w.brushCanvas, &w.brushSidebar, &w.brushCard, &w.brushCardTint} {
		if *b != 0 {
			procDeleteObjectSetupStubUI.Call(uintptr(*b))
			*b = 0
		}
	}
}

func (w *installerWindow) applyDWMTitleBar() {
	if procDwmSetWindowAttrSetupStubUI.Find() != nil || w.hwnd == 0 {
		return
	}
	captionCol := colCanvas
	textCol := colTextPrimary
	borderCol := colBorder
	procDwmSetWindowAttrSetupStubUI.Call(uintptr(w.hwnd), installerDwmCaption, uintptr(unsafe.Pointer(&captionCol)), 4)
	procDwmSetWindowAttrSetupStubUI.Call(uintptr(w.hwnd), installerDwmText, uintptr(unsafe.Pointer(&textCol)), 4)
	procDwmSetWindowAttrSetupStubUI.Call(uintptr(w.hwnd), installerDwmBorder, uintptr(unsafe.Pointer(&borderCol)), 4)
}

func (w *installerWindow) render() {
	w.destroyPageControls()
	switch w.page {
	case installerPageWelcome:
		w.buildWelcomeControls()
	case installerPageOptions:
		w.buildOptionsControls()
	case installerPageAgreement:
		w.buildAgreementControls()
	case installerPageInstalling:
		w.buildInstallingControls()
	case installerPageComplete:
		w.buildCompleteControls()
	case installerPageError:
		w.buildErrorControls()
	}
	procInvalidateRectSetupStubUI.Call(uintptr(w.hwnd), 0, 0)
	procUpdateWindowSetupStubUI.Call(uintptr(w.hwnd))
}

func (w *installerWindow) buildWelcomeControls() {
	w.addOwnerButton(706, 316, 62, 30, "更改 ›", installerIDChangeDir, btnKindGhost)
	w.agreement = w.addCheckbox(280, 428, 310, 24, "我已阅读并同意《"+w.displayName+" 用户协议》", w.agreed, installerIDAgreement, w.brushCanvas, colCanvas)
	w.addOwnerButton(596, 425, 76, 28, "查看协议", installerIDViewAgreement, btnKindGhost)

	w.addOwnerButton(280, 488, 112, 36, "自定义选项", installerIDCustomize, btnKindSecondary)
	w.addOwnerButton(574, 488, 84, 36, "取消", installerIDCancel, btnKindSecondary)
	w.primaryBtn = w.addOwnerButton(670, 488, 114, 36, "立即安装", installerIDNext, btnKindPrimary)
	w.syncPrimaryEnabled()
}

func (w *installerWindow) buildOptionsControls() {
	w.pathEdit = w.addEdit(308, 159, 360, 20, w.draft.InstallDir, installerESAutoHScroll, installerIDPath, w.brushCanvas, colCanvas)
	w.addOwnerButton(688, 150, 78, 36, "浏览…", installerIDBrowse, btnKindSecondary)

	w.desktop = w.addCheckbox(298, 326, 210, 24, "创建桌面快捷方式", w.draft.CreateDesktopShortcut, installerIDDesktop, w.brushCard, colCard)
	w.autostart = w.addCheckbox(526, 326, 220, 24, "开机随 Windows 启动", w.draft.AutoStart, installerIDAutostart, w.brushCard, colCard)
	w.launch = w.addCheckbox(298, 364, 280, 24, "安装完成后立即启动 "+w.displayName, w.draft.LaunchAfterInstall, installerIDLaunch, w.brushCard, colCard)
	if !w.disableFileSearchService {
		w.indexSvc = w.addCheckbox(298, 400, 450, 24, "安装后台服务（文件索引与进程网络，需管理员权限）", w.draft.InstallFileSearchService, installerIDIndexSvc, w.brushCard, colCard)
	}

	w.addOwnerButton(280, 488, 96, 36, "← 返回", installerIDBack, btnKindSecondary)
	w.addOwnerButton(574, 488, 84, 36, "取消", installerIDCancel, btnKindSecondary)
	w.primaryBtn = w.addOwnerButton(670, 488, 114, 36, "开始安装", installerIDNext, btnKindPrimary)
}

func (w *installerWindow) buildAgreementControls() {
	text := installerAgreementContent(w.displayName, w.productName)
	w.agreeEdit = w.addEdit(298, 122, 468, 308, text, installerESMultiline|installerESReadOnly|installerESAutoVScroll|installerWSVScroll, 0, w.brushCard, colCard)
	w.addOwnerButton(280, 488, 96, 36, "← 返回", installerIDBack, btnKindSecondary)
	w.primaryBtn = w.addOwnerButton(656, 488, 128, 36, "同意并返回", installerIDAcceptAgree, btnKindPrimary)
}

func (w *installerWindow) buildInstallingControls() {
	btn := w.addOwnerButton(670, 488, 114, 36, "正在安装…", installerIDNext, btnKindPrimary)
	procEnableWindowSetupStubUI.Call(uintptr(btn), 0)
}

func (w *installerWindow) buildCompleteControls() {
	w.launchDone = w.addCheckbox(280, 344, 340, 24, "关闭向导后立即启动 "+w.displayName, w.draft.LaunchAfterInstall, installerIDLaunchDone, w.brushCanvas, colCanvas)
	w.primaryBtn = w.addOwnerButton(670, 488, 114, 36, "完成", installerIDNext, btnKindPrimary)
}

func (w *installerWindow) buildErrorControls() {
	w.installMu.Lock()
	errMsg := ""
	if w.installErr != nil {
		errMsg = w.installErr.Error()
	}
	w.installMu.Unlock()
	w.errorEdit = w.addEdit(298, 144, 468, 250, errMsg, installerESMultiline|installerESReadOnly|installerESAutoVScroll|installerWSVScroll, 0, w.brushCard, colCard)
	w.addOwnerButton(280, 488, 112, 36, "← 返回修改", installerIDBack, btnKindSecondary)
	w.primaryBtn = w.addOwnerButton(670, 488, 114, 36, "关闭", installerIDCancel, btnKindPrimary)
}

func (w *installerWindow) syncPrimaryEnabled() {
	if w.primaryBtn == 0 {
		return
	}
	enable := uintptr(0)
	if w.agreed {
		enable = 1
	}
	procEnableWindowSetupStubUI.Call(uintptr(w.primaryBtn), enable)
	procInvalidateRectSetupStubUI.Call(uintptr(w.primaryBtn), 0, 0)
}

func (w *installerWindow) paintWindow() {
	var ps installerPaintStruct
	hdc, _, _ := procBeginPaintSetupStubUI.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaintSetupStubUI.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&ps)))

	var client installerRect
	procGetClientRectSetupStubUI.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&client)))
	width := client.Right - client.Left
	height := client.Bottom - client.Top
	if width <= 0 || height <= 0 {
		return
	}

	memDC, _, _ := procCreateCompatibleDCSetupStubUI.Call(hdc)
	if memDC == 0 {
		return
	}
	defer procDeleteDCSetupStubUI.Call(memDC)

	bmp, _, _ := procCreateCompatibleBmpSetupStub.Call(hdc, uintptr(width), uintptr(height))
	if bmp == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(bmp)

	oldBmp, _, _ := procSelectObjectSetupStubUI.Call(memDC, bmp)
	defer procSelectObjectSetupStubUI.Call(memDC, oldBmp)

	// 1. Main canvas + Left brand sidebar + Footer bar.
	fillSolidRect(memDC, 0, 0, width, height, colCanvas)
	sidebarW := w.s(installerSidebarWidth)
	footerTop := height - w.s(installerFooterHeight)
	fillSolidRect(memDC, 0, 0, sidebarW, height, colSidebar)
	fillSolidRect(memDC, sidebarW, footerTop, width, height, colCard)
	// Crisp 1px hairlines.
	fillSolidRect(memDC, sidebarW-1, 0, sidebarW, height, colBorder)
	fillSolidRect(memDC, sidebarW, footerTop, width, footerTop+1, colBorder)

	// 2. Left sidebar content.
	w.paintSidebar(memDC, sidebarW, height)

	// 3. Active page content.
	switch w.page {
	case installerPageWelcome:
		w.paintWelcomePage(memDC)
	case installerPageOptions:
		w.paintOptionsPage(memDC)
	case installerPageAgreement:
		w.paintAgreementPage(memDC)
	case installerPageInstalling:
		w.paintInstallingPage(memDC)
	case installerPageComplete:
		w.paintCompletePage(memDC)
	case installerPageError:
		w.paintErrorPage(memDC)
	}

	procBitBltSetupStubUI.Call(hdc, 0, 0, uintptr(width), uintptr(height), memDC, 0, 0, 0x00CC0020) // SRCCOPY
}

func (w *installerWindow) paintSidebar(hdc uintptr, sidebarW, height int32) {
	// Brand icon card (48x48 rounded white tile with real embedded icon).
	drawRoundCard(hdc, w.s(26), w.s(28), w.s(74), w.s(76), w.s(12), colCard, colBorder)
	if w.appIcon != 0 {
		procDrawIconExSetupStubUI.Call(hdc, uintptr(w.s(34)), uintptr(w.s(36)), uintptr(w.appIcon), uintptr(w.s(32)), uintptr(w.s(32)), 0, 0, installerDI_NORMAL)
	}
	drawTextBox(hdc, w.displayName, w.s(86), w.s(30), w.s(232), w.s(54), w.fontBrand, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTEndEllipsis|installerDTNoPrefix)

	// Version badge pill.
	verText := w.version
	if verText != "" && !strings.HasPrefix(strings.ToLower(verText), "v") && !strings.EqualFold(verText, "dev") {
		verText = "v" + verText
	}
	pillW := w.s(int32(len(verText)*8 + 20))
	if pillW < w.s(46) {
		pillW = w.s(46)
	}
	if pillW > w.s(126) {
		pillW = w.s(126)
	}
	drawRoundCard(hdc, w.s(86), w.s(56), w.s(86)+pillW, w.s(76), w.s(10), colAccentSoft, colAccentSoft)
	drawTextBox(hdc, verText, w.s(86), w.s(56), w.s(86)+pillW, w.s(76), w.fontBadge, colAccentText, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)

	// Concise tagline + hairline divider.
	tagline := "本地文档 · 自动脱敏 · MCP"
	if !w.disableFileSearchService {
		tagline = "本地优先 · 桌面效率工具中心"
	}
	drawTextBox(hdc, tagline, w.s(26), w.s(92), w.s(226), w.s(112), w.fontSmall, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	fillSolidRect(hdc, w.s(26), w.s(122), sidebarW-w.s(26), w.s(123), colBorder)

	// 3-step vertical timeline stepper.
	type stepSpec struct {
		title string
		sub   string
	}
	steps := []stepSpec{
		{"欢迎安装", "特性概览与许可协议"},
		{"自定义选项", "目录、快捷方式与启动"},
		{"安装与完成", "部署程序并创建入口"},
	}
	activeStep := 0
	allDone := false
	switch w.page {
	case installerPageWelcome, installerPageAgreement:
		activeStep = 0
	case installerPageOptions:
		activeStep = 1
	case installerPageInstalling, installerPageError:
		activeStep = 2
	case installerPageComplete:
		activeStep = 2
		allDone = true
	}

	cx := w.s(38)
	for i, step := range steps {
		top := w.s(int32(146 + i*66))
		if i < len(steps)-1 {
			lineCol := colBorder
			if i < activeStep || allDone {
				lineCol = colSuccess
			}
			fillSolidRect(hdc, cx-w.s(1), top+w.s(26), cx+w.s(1), top+w.s(66), lineCol)
		}

		isDone := i < activeStep || allDone
		isActive := i == activeStep && !allDone

		if isActive {
			drawRoundCard(hdc, w.s(16), top-w.s(8), sidebarW-w.s(16), top+w.s(42), w.s(10), colCanvas, colBorderSoft)
		}

		badgeFill, badgeBorder, badgeTextCol := colCard, colBorder, colTextMuted
		badgeText := fmt.Sprintf("%d", i+1)
		titleCol := colTextMuted
		subCol := colTextMuted
		titleFont := w.fontBody
		if isDone {
			badgeFill, badgeBorder, badgeTextCol = colSuccessSoft, colSuccess, colSuccess
			badgeText = "✓"
			titleCol = colTextBody
		} else if isActive {
			badgeFill, badgeBorder, badgeTextCol = colAccent, colAccent, colCard
			titleCol = colTextPrimary
			titleFont = w.fontBodyB
		}

		drawCircle(hdc, cx-w.s(12), top+w.s(4), cx+w.s(12), top+w.s(28), badgeFill, badgeBorder)
		drawTextBox(hdc, badgeText, cx-w.s(12), top+w.s(4), cx+w.s(12), top+w.s(28), w.fontBadge, badgeTextCol, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)
		drawTextBox(hdc, step.title, w.s(62), top+w.s(1), sidebarW-w.s(20), top+w.s(21), titleFont, titleCol, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
		drawTextBox(hdc, step.sub, w.s(62), top+w.s(20), sidebarW-w.s(20), top+w.s(38), w.fontSmall, subCol, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	}

	// Bottom trust badge card inside sidebar.
	cardTop := height - w.s(86)
	cardBot := height - w.s(22)
	drawRoundCard(hdc, w.s(20), cardTop, sidebarW-w.s(20), cardBot, w.s(10), colCanvas, colBorderSoft)
	drawCircle(hdc, w.s(32), cardTop+w.s(14), w.s(40), cardTop+w.s(22), colSuccess, colSuccess)
	badgeTitle := "独立绿色安装"
	badgeDesc := "无需管理员权限，数据独立存放"
	if !w.disableFileSearchService {
		badgeTitle = "安全无损升级"
		badgeDesc = "自动保留 %APPDATA% 用户数据"
	}
	drawTextBox(hdc, badgeTitle, w.s(48), cardTop+w.s(10), sidebarW-w.s(28), cardTop+w.s(28), w.fontBadge, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, badgeDesc, w.s(32), cardTop+w.s(30), sidebarW-w.s(28), cardBot-w.s(8), w.fontSmall, colTextMuted, installerDTLeft|installerDTWordBreak|installerDTNoPrefix)
}

func (w *installerWindow) paintWelcomePage(hdc uintptr) {
	drawTextBox(hdc, "欢迎安装 "+w.displayName, w.s(280), w.s(32), w.s(784), w.s(68), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, installerSubtitle(w.disableFileSearchService), w.s(280), w.s(74), w.s(784), w.s(118), w.fontBody, colTextMuted, installerDTLeft|installerDTWordBreak|installerDTNoPrefix)

	// Feature highlights card.
	drawRoundCard(hdc, w.s(280), w.s(132), w.s(784), w.s(282), w.s(12), colCard, colBorder)
	drawTextBox(hdc, "包含核心能力", w.s(302), w.s(148), w.s(760), w.s(168), w.fontSection, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	for i, item := range installerFeatureHighlights(w.disableFileSearchService) {
		y := w.s(int32(180 + i*31))
		drawCircle(hdc, w.s(304), y+w.s(7), w.s(311), y+w.s(14), colAccent, colAccent)
		drawTextBox(hdc, item, w.s(322), y, w.s(764), y+w.s(24), w.fontBody, colTextBody, installerDTLeft|installerDTSingleLine|installerDTEndEllipsis|installerDTNoPrefix)
	}

	// Target install path preview card.
	drawRoundCard(hdc, w.s(280), w.s(298), w.s(784), w.s(364), w.s(10), colCardTint, colBorder)
	drawTextBox(hdc, "默认安装位置", w.s(298), w.s(309), w.s(680), w.s(327), w.fontSmall, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, w.draft.InstallDir, w.s(298), w.s(331), w.s(696), w.s(353), w.fontPath, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTPathEllipsis|installerDTNoPrefix)
}

func (w *installerWindow) paintOptionsPage(hdc uintptr) {
	drawTextBox(hdc, "自定义安装选项", w.s(280), w.s(28), w.s(784), w.s(62), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "调整安装目录、桌面快捷方式与启动偏好，完成后点击「开始安装」。", w.s(280), w.s(66), w.s(784), w.s(92), w.fontBody, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)

	// Card 1: Install Directory.
	drawRoundCard(hdc, w.s(280), w.s(106), w.s(784), w.s(232), w.s(12), colCard, colBorder)
	drawTextBox(hdc, "安装目录", w.s(298), w.s(122), w.s(760), w.s(142), w.fontSection, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawRoundCard(hdc, w.s(298), w.s(150), w.s(678), w.s(186), w.s(8), colCanvas, colBorder)
	dirNote := fmt.Sprintf("用户数据独立保存在 %%APPDATA%%\\%s，与主程序互不干扰。", w.productName)
	if !w.disableFileSearchService {
		dirNote = fmt.Sprintf("升级安装会自动保留 %%APPDATA%%\\%s 中的全部用户数据。", w.productName)
	}
	drawTextBox(hdc, dirNote, w.s(298), w.s(196), w.s(766), w.s(218), w.fontSmall, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTEndEllipsis|installerDTNoPrefix)

	// Card 2: Shortcuts & Startup.
	drawRoundCard(hdc, w.s(280), w.s(248), w.s(784), w.s(446), w.s(12), colCard, colBorder)
	drawTextBox(hdc, "快捷方式与启动", w.s(298), w.s(264), w.s(760), w.s(284), w.fontSection, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "开始菜单应用与卸载入口", w.s(298), w.s(294), w.s(490), w.s(314), w.fontBody, colTextBody, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawRoundCard(hdc, w.s(498), w.s(293), w.s(608), w.s(315), w.s(10), colSuccessSoft, colSuccessSoft)
	drawTextBox(hdc, "必需 · 自动创建", w.s(498), w.s(293), w.s(608), w.s(315), w.fontBadge, colSuccess, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)
}

func (w *installerWindow) paintAgreementPage(hdc uintptr) {
	drawTextBox(hdc, w.displayName+" 用户协议", w.s(280), w.s(28), w.s(784), w.s(62), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "请阅读以下条款，点击「同意并返回」继续安装。", w.s(280), w.s(66), w.s(784), w.s(92), w.fontBody, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawRoundCard(hdc, w.s(280), w.s(106), w.s(784), w.s(446), w.s(12), colCard, colBorder)
}

func (w *installerWindow) paintInstallingPage(hdc uintptr) {
	drawTextBox(hdc, "正在安装 "+w.displayName+"…", w.s(280), w.s(46), w.s(784), w.s(82), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "正在解压应用文件并配置开始菜单快捷方式，请勿关闭窗口。", w.s(280), w.s(88), w.s(784), w.s(114), w.fontBody, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)

	drawRoundCard(hdc, w.s(280), w.s(146), w.s(784), w.s(304), w.s(12), colCard, colBorder)
	stages := []string{
		"正在准备安装环境并校验安装包…",
		"正在解压应用文件至目标目录…",
		"正在创建开始菜单与卸载快捷方式…",
	}
	stageText := stages[(w.animTick/25)%len(stages)]
	drawTextBox(hdc, stageText, w.s(304), w.s(172), w.s(760), w.s(196), w.fontSection, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)

	// Smooth ping-pong warm amber indeterminate progress bar.
	trackL, trackT, trackR, trackB := w.s(304), w.s(214), w.s(760), w.s(226)
	drawRoundCard(hdc, trackL, trackT, trackR, trackB, w.s(6), colCardTint, colBorderSoft)
	trackW := trackR - trackL
	pillW := trackW * 30 / 100
	half := 42
	phase := w.animTick % (half * 2)
	if phase >= half {
		phase = half*2 - 1 - phase
	}
	offset := int32(phase) * (trackW - pillW) / int32(half-1)
	drawRoundCard(hdc, trackL+offset, trackT, trackL+offset+pillW, trackB, w.s(6), colAccent, colAccent)

	drawTextBox(hdc, "目标目录："+w.draft.InstallDir, w.s(304), w.s(250), w.s(760), w.s(274), w.fontPath, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTPathEllipsis|installerDTNoPrefix)
}

func (w *installerWindow) paintCompletePage(hdc uintptr) {
	drawCircle(hdc, w.s(280), w.s(40), w.s(328), w.s(88), colSuccessSoft, colSuccess)
	drawTextBox(hdc, "✓", w.s(280), w.s(40), w.s(328), w.s(88), w.fontHero, colSuccess, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "安装完成", w.s(344), w.s(38), w.s(784), w.s(72), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, w.displayName+" 已就绪，可随时从开始菜单或桌面启动。", w.s(344), w.s(76), w.s(784), w.s(100), w.fontBody, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)

	drawRoundCard(hdc, w.s(280), w.s(126), w.s(784), w.s(318), w.s(12), colCard, colBorder)
	installDir := w.draft.InstallDir
	w.installMu.Lock()
	if w.installResult.InstallDir != "" {
		installDir = w.installResult.InstallDir
	}
	w.installMu.Unlock()

	shortcutsSummary := "开始菜单应用与卸载入口已创建"
	if w.draft.CreateDesktopShortcut {
		shortcutsSummary += " · 桌面快捷方式已创建"
	}
	rows := [][2]string{
		{"安装目录", installDir},
		{"用户数据", fmt.Sprintf("%%APPDATA%%\\%s（独立保存，卸载默认保留）", w.productName)},
		{"应用入口", shortcutsSummary},
	}
	for i, row := range rows {
		y := w.s(int32(142 + i*58))
		if i > 0 {
			fillSolidRect(hdc, w.s(302), y-w.s(8), w.s(762), y-w.s(7), colBorderSoft)
		}
		drawTextBox(hdc, row[0], w.s(302), y, w.s(760), y+w.s(18), w.fontSmall, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
		drawTextBox(hdc, row[1], w.s(302), y+w.s(20), w.s(760), y+w.s(42), w.fontBody, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTPathEllipsis|installerDTNoPrefix)
	}
}

func (w *installerWindow) paintErrorPage(hdc uintptr) {
	drawCircle(hdc, w.s(280), w.s(40), w.s(328), w.s(88), colErrorSoft, colError)
	drawTextBox(hdc, "!", w.s(280), w.s(40), w.s(328), w.s(88), w.fontHero, colError, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "安装未能完成", w.s(344), w.s(38), w.s(784), w.s(72), w.fontHero, colTextPrimary, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawTextBox(hdc, "请检查下方错误详情，返回修改路径或关闭占用的程序后重试。", w.s(344), w.s(76), w.s(784), w.s(100), w.fontBody, colTextMuted, installerDTLeft|installerDTSingleLine|installerDTNoPrefix)
	drawRoundCard(hdc, w.s(280), w.s(126), w.s(784), w.s(414), w.s(12), colCard, colBorder)
}

func (w *installerWindow) drawOwnerButton(dis *installerDrawItemStruct) {
	meta, ok := w.btnMeta[dis.HwndItem]
	if !ok {
		return
	}
	rc := dis.RcItem
	pressed := dis.ItemState&installerODSSelected != 0
	disabled := dis.ItemState&installerODSDisabled != 0
	hovered := w.hoveredBtn == dis.HwndItem && !disabled

	// Paint surrounding parent canvas first so rounded corners stay crisp.
	parentBg := colCard
	if meta.kind == btnKindGhost {
		if dis.CtlID == installerIDChangeDir {
			parentBg = colCardTint
		} else {
			parentBg = colCanvas
		}
	}
	fillSolidRect(dis.HDC, rc.Left, rc.Top, rc.Right, rc.Bottom, parentBg)

	var bg, border, txt uint32
	font := w.fontBody
	switch meta.kind {
	case btnKindPrimary:
		font = w.fontBodyB
		switch {
		case disabled:
			bg, border, txt = colBtnDisabled, colBtnDisabled, colDisabledTxt
		case pressed:
			bg, border, txt = colAccentPress, colAccentPress, colCard
		case hovered:
			bg, border, txt = colAccentHover, colAccentHover, colCard
		default:
			bg, border, txt = colAccent, colAccent, colCard
		}
	case btnKindSecondary:
		switch {
		case disabled:
			bg, border, txt = colBtnDisabled, colBorderSoft, colDisabledTxt
		case pressed:
			bg, border, txt = colBtnSecPress, colBorder, colTextPrimary
		case hovered:
			bg, border, txt = colBtnSecHover, colBorder, colTextPrimary
		default:
			bg, border, txt = colBtnSecBg, colBorder, colTextPrimary
		}
	case btnKindGhost:
		font = w.fontSmall
		switch {
		case disabled:
			bg, border, txt = parentBg, parentBg, colDisabledTxt
		case pressed:
			bg, border, txt = colAccentSoft, colAccentSoft, colAccentPress
		case hovered:
			bg, border, txt = colAccentSoft, colAccentSoft, colAccentText
		default:
			bg, border, txt = parentBg, parentBg, colAccentText
		}
	}

	radius := w.s(8)
	if meta.kind == btnKindGhost {
		radius = w.s(6)
	}
	drawRoundCard(dis.HDC, rc.Left, rc.Top, rc.Right, rc.Bottom, radius, bg, border)
	drawTextBox(dis.HDC, meta.label, rc.Left, rc.Top, rc.Right, rc.Bottom, font, txt, installerDTCenter|installerDTVCenter|installerDTSingleLine|installerDTNoPrefix)
}

func (w *installerWindow) addOwnerButton(x, y, width, height int32, text string, id int, kind installerButtonKind) windows.Handle {
	style := uint32(installerWSChild | installerWSVisible | installerWSTabStop | installerBSOwnerDraw)
	h := w.addControl("BUTTON", text, style, x, y, width, height, id, w.fontBody)
	if h != 0 {
		w.btnMeta[h] = installerButtonMeta{kind: kind, label: text}
		orig, _, _ := procSetWindowLongPtrSetupStubUI.Call(uintptr(h), installerGWLPWndProc, installerButtonProcCallback)
		if orig != 0 {
			w.btnOrigProc[h] = orig
		}
	}
	return h
}

func (w *installerWindow) addCheckbox(x, y, width, height int32, text string, checked bool, id int, brush windows.Handle, bgColor uint32) windows.Handle {
	h := w.addControl("BUTTON", text, installerWSChild|installerWSVisible|installerWSTabStop|installerBSAutoCheckbox, x, y, width, height, id, w.fontBody)
	if h != 0 {
		w.controlText[h] = colTextBody
		w.controlBrushes[h] = brush
		w.controlBgColor[h] = bgColor
		w.setChecked(h, checked)
	}
	return h
}

func (w *installerWindow) addEdit(x, y, width, height int32, text string, extraStyle uint32, id int, brush windows.Handle, bgColor uint32) windows.Handle {
	h := w.addControl("EDIT", text, installerWSChild|installerWSVisible|installerWSTabStop|extraStyle, x, y, width, height, id, w.fontPath)
	if h != 0 {
		w.controlText[h] = colTextPrimary
		w.controlBrushes[h] = brush
		w.controlBgColor[h] = bgColor
	}
	return h
}

func (w *installerWindow) addControl(className, text string, style uint32, x, y, width, height int32, id int, font uintptr) windows.Handle {
	classNamePtr, err := windows.UTF16PtrFromString(className)
	if err != nil {
		w.err = err
		return 0
	}
	textPtr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		w.err = err
		return 0
	}
	hwnd, _, createErr := procCreateWindowExSetupStubUI.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(textPtr)),
		uintptr(style),
		uintptr(w.s(x)),
		uintptr(w.s(y)),
		uintptr(w.s(width)),
		uintptr(w.s(height)),
		uintptr(w.hwnd),
		uintptr(id),
		uintptr(w.instance),
		0,
	)
	if hwnd == 0 {
		w.err = installerWin32Error("create installer control", createErr)
		return 0
	}
	if font == 0 {
		font = w.fontBody
	}
	if font != 0 {
		procSendMessageSetupStubUI.Call(hwnd, installerWMSetFont, font, 1)
	}
	h := windows.Handle(hwnd)
	w.pageControls = append(w.pageControls, h)
	return h
}

func installerButtonProc(hwnd uintptr, message uint32, wParam uintptr, lParam uintptr) uintptr {
	w := activeInstallerWindow
	h := windows.Handle(hwnd)
	var orig uintptr
	if w != nil {
		orig = w.btnOrigProc[h]
	}
	if w != nil {
		switch message {
		case installerWMMouseMove:
			if !w.btnTracking[h] {
				tme := installerTrackMouseEvent{
					Size:      uint32(unsafe.Sizeof(installerTrackMouseEvent{})),
					Flags:     installerTMELeave,
					HwndTrack: h,
				}
				procTrackMouseEventSetupStubUI.Call(uintptr(unsafe.Pointer(&tme)))
				w.btnTracking[h] = true
			}
			if w.hoveredBtn != h {
				prev := w.hoveredBtn
				w.hoveredBtn = h
				if prev != 0 {
					procInvalidateRectSetupStubUI.Call(uintptr(prev), 0, 0)
				}
				procInvalidateRectSetupStubUI.Call(hwnd, 0, 0)
			}
		case installerWMMouseLeave:
			w.btnTracking[h] = false
			if w.hoveredBtn == h {
				w.hoveredBtn = 0
				procInvalidateRectSetupStubUI.Call(hwnd, 0, 0)
			}
		case installerWMSetCursor:
			enabled, _, _ := procIsWindowEnabledSetupStubUI.Call(hwnd)
			if enabled != 0 && w.handCur != 0 {
				procSetCursorSetupStubUI.Call(uintptr(w.handCur))
				return 1
			}
		}
	}
	if orig != 0 {
		ret, _, _ := procCallWindowProcSetupStubUI.Call(orig, hwnd, uintptr(message), wParam, lParam)
		return ret
	}
	ret, _, _ := procDefWindowProcSetupStubUI.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func installerWindowProc(hwnd uintptr, message uint32, wParam uintptr, lParam uintptr) uintptr {
	w := activeInstallerWindow
	switch message {
	case installerWMEraseBkgnd:
		return 1
	case installerWMPaint:
		if w != nil {
			w.paintWindow()
			return 0
		}
	case installerWMDrawItem:
		if w != nil && lParam != 0 {
			dis := (*installerDrawItemStruct)(lParamPtr(lParam))
			w.drawOwnerButton(dis)
			return 1
		}
	case installerWMTimer:
		if w != nil && wParam == installerTimerProgress && w.page == installerPageInstalling {
			w.animTick++
			procInvalidateRectSetupStubUI.Call(hwnd, 0, 0)
			return 0
		}
	case installerWMInstallComplete:
		if w != nil {
			w.onInstallComplete()
			return 0
		}
	case installerWMDPIChanged:
		if w != nil {
			newDPI := uint32(wParam & 0xffff)
			if newDPI >= 96 && newDPI != w.dpi {
				w.dpi = newDPI
				w.initFontsAndIcons()
				if lParam != 0 {
					rc := (*installerRect)(lParamPtr(lParam))
					procSetWindowPosSetupStubUI.Call(hwnd, 0, uintptr(rc.Left), uintptr(rc.Top), uintptr(rc.Right-rc.Left), uintptr(rc.Bottom-rc.Top), installerSWPNoZOrder|installerSWPNoActivate)
				}
				w.render()
			}
			return 0
		}
	case installerWMCommand:
		id := int(wParam & 0xffff)
		if w != nil {
			switch id {
			case installerIDNext, 1:
				w.handlePrimary()
				return 0
			case installerIDBack:
				w.handleBack()
				return 0
			case installerIDCancel, 2:
				w.cancel()
				return 0
			case installerIDBrowse:
				w.browseInstallDir()
				return 0
			case installerIDCustomize, installerIDChangeDir:
				w.page = installerPageOptions
				w.render()
				return 0
			case installerIDViewAgreement:
				w.page = installerPageAgreement
				w.render()
				return 0
			case installerIDAcceptAgree:
				w.agreed = true
				w.page = installerPageWelcome
				w.render()
				return 0
			case installerIDAgreement:
				w.agreed = w.isChecked(w.agreement)
				w.syncPrimaryEnabled()
				return 0
			}
		}
	case installerWMColorStatic, installerWMColorButton, installerWMColorEdit:
		if w != nil {
			return w.controlColor(wParam, windows.Handle(lParam), message == installerWMColorEdit)
		}
	case installerWMClose:
		if w != nil {
			if w.page == installerPageInstalling {
				return 0
			}
			if w.page == installerPageComplete {
				w.finishCompleted()
				return 0
			}
			w.cancel()
			return 0
		}
	case installerWMDestroy:
		procKillTimerSetupStubUI.Call(hwnd, installerTimerProgress)
		procPostQuitMessageSetupStubUI.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcSetupStubUI.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func (w *installerWindow) handlePrimary() {
	switch w.page {
	case installerPageWelcome:
		if !w.agreed {
			ShowError(w.displayName+" 安装", "请先阅读并同意用户协议。")
			return
		}
		w.beginInstall()
	case installerPageOptions:
		if !w.saveOptions() {
			return
		}
		w.beginInstall()
	case installerPageComplete:
		w.finishCompleted()
	}
}

func (w *installerWindow) handleBack() {
	switch w.page {
	case installerPageOptions:
		w.saveOptionsQuiet()
		w.page = installerPageWelcome
		w.render()
	case installerPageAgreement:
		w.page = installerPageWelcome
		w.render()
	case installerPageError:
		w.page = installerPageOptions
		w.render()
	}
}

func (w *installerWindow) beginInstall() {
	w.page = installerPageInstalling
	w.animTick = 0
	w.render()
	procSetTimerSetupStubUI.Call(uintptr(w.hwnd), installerTimerProgress, 33, 0)

	runOpts := w.options
	runOpts.Args = w.draft.installOnlyArgs()
	payload := w.payload
	hwnd := w.hwnd
	go func() {
		res, err := Run(payload, runOpts)
		w.installMu.Lock()
		w.installResult = res
		w.installErr = err
		w.installMu.Unlock()
		procPostMessageSetupStubUI.Call(uintptr(hwnd), installerWMInstallComplete, 0, 0)
	}()
}

func (w *installerWindow) onInstallComplete() {
	procKillTimerSetupStubUI.Call(uintptr(w.hwnd), installerTimerProgress)
	w.installMu.Lock()
	err := w.installErr
	w.installMu.Unlock()
	if err != nil {
		w.page = installerPageError
		w.render()
		return
	}
	w.cancelled = false
	w.page = installerPageComplete
	w.render()
}

func (w *installerWindow) finishCompleted() {
	shouldLaunch := w.draft.LaunchAfterInstall
	if w.launchDone != 0 {
		shouldLaunch = w.isChecked(w.launchDone)
	}
	w.cancelled = false
	if shouldLaunch {
		installDir := w.draft.InstallDir
		w.installMu.Lock()
		if w.installResult.InstallDir != "" {
			installDir = w.installResult.InstallDir
		}
		w.installMu.Unlock()
		exePath := filepath.Join(installDir, strings.ToLower(w.productName)+".exe")
		_ = launchAppFn(exePath)
	}
	procDestroyWindowSetupStubUI.Call(uintptr(w.hwnd))
}

func (w *installerWindow) saveOptionsQuiet() {
	if w.pathEdit != 0 {
		if dir := strings.TrimSpace(w.windowText(w.pathEdit)); dir != "" {
			w.draft.InstallDir = filepath.Clean(dir)
		}
	}
	if w.desktop != 0 {
		w.draft.CreateDesktopShortcut = w.isChecked(w.desktop)
	}
	if w.autostart != 0 {
		w.draft.AutoStart = w.isChecked(w.autostart)
	}
	if w.launch != 0 {
		w.draft.LaunchAfterInstall = w.isChecked(w.launch)
	}
	if !w.disableFileSearchService && w.indexSvc != 0 {
		w.draft.InstallFileSearchService = w.isChecked(w.indexSvc)
	}
}

func (w *installerWindow) saveOptions() bool {
	installDir := strings.TrimSpace(w.windowText(w.pathEdit))
	if installDir == "" {
		ShowError(w.displayName+" 安装", "请选择安装目录。")
		return false
	}
	w.saveOptionsQuiet()
	return true
}

func (w *installerWindow) cancel() {
	if w.page == installerPageInstalling {
		return
	}
	w.cancelled = true
	procDestroyWindowSetupStubUI.Call(uintptr(w.hwnd))
}

func (w *installerWindow) browseInstallDir() {
	if w.pathEdit == 0 {
		return
	}
	path := browseForFolder(w.hwnd, "选择安装位置")
	if path == "" {
		return
	}
	w.setWindowText(w.pathEdit, path)
}

func (w *installerWindow) controlColor(hdc uintptr, control windows.Handle, isEdit bool) uintptr {
	if isEdit {
		procSetBkModeSetupStubUI.Call(hdc, installerOpaqueBkMode)
	} else {
		procSetBkModeSetupStubUI.Call(hdc, installerTransparentBkMode)
	}
	if color, ok := w.controlText[control]; ok {
		procSetTextColorSetupStubUI.Call(hdc, uintptr(color))
	}
	if bg, ok := w.controlBgColor[control]; ok {
		procSetBkColorSetupStubUI.Call(hdc, uintptr(bg))
	}
	if brush, ok := w.controlBrushes[control]; ok && brush != 0 {
		return uintptr(brush)
	}
	return uintptr(w.brushCanvas)
}

func (w *installerWindow) destroyPageControls() {
	w.hoveredBtn = 0
	for _, control := range w.pageControls {
		if control != 0 {
			if orig, ok := w.btnOrigProc[control]; ok && orig != 0 {
				procSetWindowLongPtrSetupStubUI.Call(uintptr(control), installerGWLPWndProc, orig)
				delete(w.btnOrigProc, control)
			}
			procDestroyWindowSetupStubUI.Call(uintptr(control))
			delete(w.controlText, control)
			delete(w.controlBrushes, control)
			delete(w.controlBgColor, control)
			delete(w.btnMeta, control)
			delete(w.btnTracking, control)
		}
	}
	w.pageControls = nil
	w.pathEdit = 0
	w.desktop = 0
	w.autostart = 0
	w.launch = 0
	w.launchDone = 0
	w.indexSvc = 0
	w.agreement = 0
	w.primaryBtn = 0
	w.agreeEdit = 0
	w.errorEdit = 0
}

func (w *installerWindow) setChecked(hwnd windows.Handle, checked bool) {
	value := uintptr(0)
	if checked {
		value = installerBSTChecked
	}
	procSendMessageSetupStubUI.Call(uintptr(hwnd), installerBMSetCheck, value, 0)
}

func (w *installerWindow) isChecked(hwnd windows.Handle) bool {
	if hwnd == 0 {
		return false
	}
	value, _, _ := procSendMessageSetupStubUI.Call(uintptr(hwnd), installerBMGetCheck, 0, 0)
	return value == installerBSTChecked
}

func (w *installerWindow) setWindowText(hwnd windows.Handle, text string) {
	textPtr, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	procSetWindowTextSetupStubUI.Call(uintptr(hwnd), uintptr(unsafe.Pointer(textPtr)))
}

func (w *installerWindow) windowText(hwnd windows.Handle) string {
	length, _, _ := procGetWindowTextLenSetupStubUI.Call(uintptr(hwnd))
	if length == 0 {
		return ""
	}
	buffer := make([]uint16, int(length)+1)
	procGetWindowTextSetupStubUI.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	return windows.UTF16ToString(buffer)
}

func lParamPtr(lParam uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&lParam))
}

func queryWindowDPI(hwnd windows.Handle) uint32 {
	if procGetDpiForWindowSetupStubUI.Find() != nil || hwnd == 0 {
		return 96
	}
	dpi, _, _ := procGetDpiForWindowSetupStubUI.Call(uintptr(hwnd))
	if dpi < 96 {
		return 96
	}
	return uint32(dpi)
}

func fillSolidRect(hdc uintptr, left, top, right, bottom int32, color uint32) {
	brush := createBrush(color)
	if brush == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(uintptr(brush))
	rc := installerRect{Left: left, Top: top, Right: right, Bottom: bottom}
	procFillRectSetupStubUI.Call(hdc, uintptr(unsafe.Pointer(&rc)), uintptr(brush))
}

func drawRoundCard(hdc uintptr, left, top, right, bottom, radius int32, fillColor, borderColor uint32) {
	brush := createBrush(fillColor)
	if brush == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(uintptr(brush))
	pen, _, _ := procCreatePenSetupStubUI.Call(installerPSSolid, 1, uintptr(borderColor))
	if pen == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(pen)

	oldBrush, _, _ := procSelectObjectSetupStubUI.Call(hdc, uintptr(brush))
	oldPen, _, _ := procSelectObjectSetupStubUI.Call(hdc, pen)
	procRoundRectSetupStubUI.Call(hdc, uintptr(left), uintptr(top), uintptr(right), uintptr(bottom), uintptr(radius*2), uintptr(radius*2))
	procSelectObjectSetupStubUI.Call(hdc, oldBrush)
	procSelectObjectSetupStubUI.Call(hdc, oldPen)
}

func drawCircle(hdc uintptr, left, top, right, bottom int32, fillColor, borderColor uint32) {
	brush := createBrush(fillColor)
	if brush == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(uintptr(brush))
	pen, _, _ := procCreatePenSetupStubUI.Call(installerPSSolid, 1, uintptr(borderColor))
	if pen == 0 {
		return
	}
	defer procDeleteObjectSetupStubUI.Call(pen)

	oldBrush, _, _ := procSelectObjectSetupStubUI.Call(hdc, uintptr(brush))
	oldPen, _, _ := procSelectObjectSetupStubUI.Call(hdc, pen)
	procEllipseSetupStubUI.Call(hdc, uintptr(left), uintptr(top), uintptr(right), uintptr(bottom))
	procSelectObjectSetupStubUI.Call(hdc, oldBrush)
	procSelectObjectSetupStubUI.Call(hdc, oldPen)
}

func drawTextBox(hdc uintptr, text string, left, top, right, bottom int32, font uintptr, color uint32, flags uint32) {
	u16, err := windows.UTF16FromString(text)
	if err != nil || len(u16) <= 1 {
		return
	}
	oldFont := uintptr(0)
	if font != 0 {
		oldFont, _, _ = procSelectObjectSetupStubUI.Call(hdc, font)
	}
	procSetBkModeSetupStubUI.Call(hdc, installerTransparentBkMode)
	procSetTextColorSetupStubUI.Call(hdc, uintptr(color))
	rc := installerRect{Left: left, Top: top, Right: right, Bottom: bottom}
	procDrawTextSetupStubUI.Call(hdc, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)-1), uintptr(unsafe.Pointer(&rc)), uintptr(flags))
	if oldFont != 0 {
		procSelectObjectSetupStubUI.Call(hdc, oldFont)
	}
}

func browseForFolder(owner windows.Handle, title string) string {
	displayName := make([]uint16, windows.MAX_PATH)
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return ""
	}
	info := installerBrowseInfo{
		Owner:       owner,
		DisplayName: &displayName[0],
		Title:       titlePtr,
		Flags:       installerBIFReturnFSDirs | installerBIFNewUI,
	}
	pidl, _, _ := procSHBrowseForFolderSetupStubUI.Call(uintptr(unsafe.Pointer(&info)))
	if pidl == 0 {
		return ""
	}
	defer procCoTaskMemFreeSetupStubUI.Call(pidl)
	buffer := make([]uint16, windows.MAX_PATH)
	ok, _, _ := procSHGetPathFromIDListSetupStubUI.Call(pidl, uintptr(unsafe.Pointer(&buffer[0])))
	if ok == 0 {
		return ""
	}
	return windows.UTF16ToString(buffer)
}

func loadInstallerIcon(instance windows.Handle, size int32) windows.Handle {
	name, _ := windows.UTF16PtrFromString("APP")
	icon, _, _ := procLoadImageSetupStubUI.Call(
		uintptr(instance),
		uintptr(unsafe.Pointer(name)),
		installerImageIcon,
		uintptr(size),
		uintptr(size),
		0,
	)
	if icon != 0 {
		return windows.Handle(icon)
	}
	fallback, _, _ := procLoadIconSetupStubUI.Call(0, installerIDIApplication)
	return windows.Handle(fallback)
}

func createBrush(color uint32) windows.Handle {
	brush, _, _ := procCreateSolidBrushSetupStubUI.Call(uintptr(color))
	return windows.Handle(brush)
}

func createFont(face string, height int32, weight int32) uintptr {
	var font installerLogFont
	font.Height = height
	font.Weight = weight
	font.CharSet = 1
	font.Quality = 5 // CLEARTYPE_QUALITY
	copy(font.FaceName[:], windows.StringToUTF16(face))
	handle, _, _ := procCreateFontIndirectSetupStubUI.Call(uintptr(unsafe.Pointer(&font)))
	return handle
}

func initializeInstallerCOM() bool {
	ret, _, _ := procCoInitializeExSetupStubUI.Call(0, installerCoInitApartment)
	return ret == installerCoInitOK || ret == installerCoInitSFalse
}

func isClassAlreadyRegistered(err error) bool {
	if errno, ok := err.(syscall.Errno); ok {
		return errno == 1410
	}
	return false
}

func installerWin32Error(operation string, err error) error {
	if errno, ok := err.(syscall.Errno); ok && errno == 0 {
		return fmt.Errorf("%s failed", operation)
	}
	if err == nil {
		return fmt.Errorf("%s failed", operation)
	}
	return fmt.Errorf("%s: %w", operation, err)
}
