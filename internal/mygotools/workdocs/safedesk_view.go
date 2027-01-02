package workdocsui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsTabSafeDesk   = "safedesk"
	settingsTabMirror     = "mirror"
	settingsTabCompliance = "compliance"
)

func (c *controller) loadSafeDeskDrafts() {
	if c.deps.Service == nil {
		return
	}
	cfg := c.deps.Service.SafeDeskConfig()
	c.sdPasteHK.Set(parseShortcutOrDefault(cfg.SafePasteHotkey))
	c.sdRestoreHK.Set(parseShortcutOrDefault(cfg.SafeRestoreHotkey))
	c.sdShotHK.Set(parseShortcutOrDefault(cfg.ScreenshotHotkey))
	c.sdOCRProvider.Set(cfg.OCR.Provider)
	c.sdOCRURL.Set(cfg.OCR.BaseURL)
	c.sdOCRModel.Set(cfg.OCR.Model)
	c.sdOCRKey.Set(cfg.OCR.APIKey)
	c.sdMirrorRoot.Set(cfg.Mirror.MirrorRoot)
	c.sdDraftsLoaded = true
}

func (c *controller) refreshContextMenuStatusAsync() {
	go func() {
		st := wd.QuerySafeContextMenuStatus()
		c.post(func() {
			c.ctxMenuStatus.Set(st)
		})
	}()
}

func formatKeyShortcutCombo(ks ui.KeyShortcut) string {
	if ks.IsZero() {
		return ""
	}
	// Accelerator() outputs standard "Ctrl+Shift+V" / "Super+Shift+V" format accepted by backend hotkey parser.
	acc := ks.Accelerator()
	if acc != "" {
		return acc
	}
	return ks.String()
}

func (c *controller) renderSettingsSafeDeskTab() {
	if c.deps.Service == nil {
		return
	}
	if !c.sdDraftsLoaded {
		c.post(c.loadSafeDeskDrafts)
	}
	if c.ctxMenuFetched.CompareAndSwap(false, true) {
		c.refreshContextMenuStatusAsync()
	}

	sdMemo := ui.NewMemoFunc(func() struct {
		cfg        wd.SafeDeskConfig
		vault      wd.VaultSecurityStatus
		hkStatuses []wd.HotkeyBindStatus
	} {
		_ = c.svcRev.Get()
		var hk []wd.HotkeyBindStatus
		if c.deps.QueryHotkeyStatuses != nil {
			hk = c.deps.QueryHotkeyStatuses()
		}
		return struct {
			cfg        wd.SafeDeskConfig
			vault      wd.VaultSecurityStatus
			hkStatuses []wd.HotkeyBindStatus
		}{
			cfg:        c.deps.Service.SafeDeskConfig(),
			vault:      c.deps.Service.VaultStatus(),
			hkStatuses: hk,
		}
	}, nil)

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			// Header
			ui.Row().Style(s.Gap(12), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text("脱敏入口与打码截图").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
					ui.Text("统一管理右键脱敏复制、悬浮投递角、全局安全热键、自动打码截图与公司自建 OCR 模型").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
				if c.deps.TriggerScreenshot != nil {
					wdButton("立即打码截图", true, func() {
						c.deps.TriggerScreenshot()
					}, s.Height(30))
				}
			})

			// Row 1: Two equal-height cards — Zero-Switch Entrypoints (left) + Global Hotkeys (right)
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				// Card 1: Zero-Switch Entrypoints
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.Zap()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("快捷脱敏入口").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					})

					// Screenshot Auto Redact
					ui.Row().Style(
						s.Padding(10, 0), s.Gap(12), s.Align(s.Center),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Text("截图自动打码（共用脱敏词库）").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
							ui.Text("截图时自动识别并遮盖词库里的敏感词和账号密码；若识图失败将自动拦截，防止原图外泄").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
						})
						wdToggle(func() bool { return sdMemo.Get().cfg.ScreenshotAutoRedact }, nil, func() {
							next := sdMemo.Peek().cfg
							next.ScreenshotAutoRedact = !next.ScreenshotAutoRedact
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
						})
					})

					// Floating Quick Drop Corner
					if c.deps.ToggleQuickDrop != nil {
						ui.Row().Style(
							s.Padding(10, 0), s.Gap(12), s.Align(s.Center),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Text("桌面右下角悬浮投递角").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
								ui.Text("默认开启：把文件拖到屏幕右下角即可选择「脱敏并复制」或「还原 AI 文件」，不用时可关闭").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
							})
							wdToggle(func() bool { return sdMemo.Get().cfg.QuickDropVisible }, nil, func() {
								next := sdMemo.Peek().cfg
								next.QuickDropVisible = !next.QuickDropVisible
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								c.deps.ToggleQuickDrop(next.QuickDropVisible)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
							})
						})
					}

					// Windows Explorer Context Menu
					if runtime.GOOS == "windows" {
						ui.Row().Style(
							s.Padding(10, 0), s.Gap(12), s.Align(s.Center),
							s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
									ui.Text("资源管理器右键「脱敏并复制文件」").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
									ui.Show(func() bool { return c.ctxMenuStatus.Get().Registered }, func() {
										ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.emeraldBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
											ui.Text("已自动注册").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
										})
									})
								})
								ui.Text("启动时自动注册：右键任意文档/图片脱敏写入剪贴板，切到豆包/DeepSeek/Kimi 直接 Ctrl+V 上传").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
							})
							ui.Show(func() bool { return c.ctxMenuStatus.Get().Registered }, func() {
								wdButton("移除右键", false, func() {
									if err := wd.UnregisterSafeContextMenu(); err != nil {
										c.showToast("移除失败: " + err.Error())
									} else {
										next := sdMemo.Peek().cfg
										next.ContextMenuEnabled = false
										_ = c.deps.Service.UpdateSafeDeskConfig(next)
										c.refreshContextMenuStatusAsync()
										c.showToast("已移除资源管理器右键菜单（下次启动不再自动注册）")
									}
								}, s.Height(28))
							}, func() {
								wdButton("一键注册", true, func() {
									if err := wd.RegisterSafeContextMenu("", ""); err != nil {
										c.showToast("注册失败: " + err.Error())
									} else {
										next := sdMemo.Peek().cfg
										next.ContextMenuEnabled = true
										_ = c.deps.Service.UpdateSafeDeskConfig(next)
										c.refreshContextMenuStatusAsync()
										c.showToast("已注册右键「方寸安全：脱敏并复制文件」")
									}
								}, s.Height(28))
							})
						})
					}
				})

				// Card 2: Global Text Safe Paste & Restore Hotkeys (with native ui.ShortcutRecorder!)
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.Keyboard()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("全局文字安全热键").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
						wdToggle(func() bool { return sdMemo.Get().cfg.HotkeysEnabled }, nil, func() {
							next := sdMemo.Peek().cfg
							next.HotkeysEnabled = !next.HotkeysEnabled
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
						})
					})

					ui.Text("点击下方录制框直接按下组合键即可设置热键；默认沿用 Ctrl+Shift+V（安全粘贴）与 Ctrl+Shift+R（还原粘贴），也可一键切至 Alt+Shift。").
						Style(s.FontSize(11), s.TextColor(pal.inkMuted))

					hkRecorderRow := func(label string, sig *ui.Signal[ui.KeyShortcut], placeholder string) {
						ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
							ui.Text(label).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Width(104), s.NoShrink(true), s.NoWrap(true))
							ui.ShortcutRecorder(sig).
								Label(label).
								Placeholder(placeholder).
								Style(s.Grow(1), s.MinWidth(0), s.Height(28))
						})
					}
					hkRecorderRow("安全粘贴脱敏", c.sdPasteHK, "按下快捷键（如 Ctrl+Shift+V）")
					hkRecorderRow("一键还原粘贴", c.sdRestoreHK, "按下快捷键（如 Ctrl+Shift+R）")
					if c.deps.ManageScreenshotHotkey && c.deps.TriggerScreenshot != nil {
						hkRecorderRow("自动打码截图", c.sdShotHK, "按下快捷键（如 Ctrl+Shift+A）")
					}

					// Live conflict diagnostics
					ui.Dynamic(func() {
						for _, st := range sdMemo.Get().hkStatuses {
							if st.ConflictError != "" {
								ui.Row().Style(
									s.Padding(6, 10), s.Gap(6), s.Radius(6),
									s.Background(pal.crimsonBg), s.BorderWidth(1), s.BorderColor(pal.crimsonBorder),
									s.Align(s.Center), s.AlignSelf(s.Stretch),
								).Children(func() {
									ui.Icon(lucide.AlertTriangle()).Style(s.Width(13), s.Height(13), s.TextColor(pal.crimson))
									ui.Text(fmt.Sprintf("%s (%s): %s", st.Label, st.Combo, st.ConflictError)).
										Style(s.FontSize(11), s.TextColor(pal.crimson), s.Grow(1), s.MinWidth(0))
								})
							}
						}
					})

					ui.Box().Style(s.Grow(1))
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						wdButton("改用 Alt+Shift 避冲突", false, func() {
							c.sdPasteHK.Set(parseShortcutOrDefault("Alt+Shift+V"))
							c.sdRestoreHK.Set(parseShortcutOrDefault("Alt+Shift+R"))
							next := sdMemo.Peek().cfg
							next.SafePasteHotkey = "Alt+Shift+V"
							next.SafeRestoreHotkey = "Alt+Shift+R"
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
							c.showToast("已切换至 Alt+Shift+V / Alt+Shift+R")
						}, s.Height(28))
						ui.Box().Style(s.Grow(1))
						wdButton("保存热键", true, func() {
							next := sdMemo.Peek().cfg
							next.SafePasteHotkey = formatKeyShortcutCombo(c.sdPasteHK.Peek())
							next.SafeRestoreHotkey = formatKeyShortcutCombo(c.sdRestoreHK.Peek())
							next.ScreenshotHotkey = formatKeyShortcutCombo(c.sdShotHK.Peek())
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
							c.showToast("已保存并重新绑定全局热键")
						}, s.Height(28))
					})
				})
			})

			// Row 2: Company Intranet OCR Model Config (masked API Key!) + Encrypted Vault Status
			ui.Row().Style(s.Gap(16), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
				// Card 3: Company OCR Model Configuration
				ui.Column().Style(
					s.Grow(13), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.ScanText()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("自建 / 外部 OCR 模型（打码截图 & 图片脱敏共用）").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
						wdToggle(func() bool { return sdMemo.Get().cfg.OCR.Enabled }, nil, func() {
							next := sdMemo.Peek().cfg
							next.OCR.Enabled = !next.OCR.Enabled
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
						})
					})
					ui.Text("配置公司内网自建 OCR（支持 OpenAI 兼容视觉接口或 Ollama），也可通过「企业配置包」一键导入；密钥经本机加密存储。").
						Style(s.FontSize(11), s.TextColor(pal.inkMuted))

					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("接口地址").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Width(76), s.NoShrink(true))
						ui.TextInput(c.sdOCRURL).Placeholder("例如 http://intranet-ocr.local:8000/v1").Style(s.Grow(1), s.MinWidth(0), s.Height(28))
					})
					ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("模型名称").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Width(76), s.NoShrink(true))
						ui.TextInput(c.sdOCRModel).Placeholder("例如 paddleocr-vl / qwen-vl-ocr").Style(s.Grow(1), s.MinWidth(0), s.Height(28))
					})
					// Masked API Key input with show/hide toggle!
					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("API Key").Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Width(76), s.NoShrink(true))
						ui.TextInput(c.sdOCRKey).
							Password(c.sdOCRKeyHidden).
							Placeholder("可选（内网免鉴权可留空，导出配置包时默认剥离）").
							Style(s.Grow(1), s.MinWidth(0), s.Height(28))
						ui.ButtonBase().Tooltip("显示或隐藏 API Key").Style(
							s.Width(28), s.Height(28), s.Radius(5),
							s.BorderWidth(1), s.BorderColor(pal.border), s.Background(pal.canvas),
							s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
							s.Hover(s.Background(pal.subtle)),
						).OnClick(func() {
							c.sdOCRKeyHidden.Set(!c.sdOCRKeyHidden.Peek())
						}).Children(func() {
							ui.Icon(func() *ui.SVG {
								if c.sdOCRKeyHidden.Get() {
									return lucide.Eye()
								}
								return lucide.EyeOff()
							}).Style(s.Width(13), s.Height(13), s.TextColor(pal.inkSecondary))
						})
					})

					ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text("未开启时使用本机识图；无法识别图片文字时将自动拦截，避免泄露原图").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.MinWidth(0))
						wdButton("保存 OCR 配置", true, func() {
							next := sdMemo.Peek().cfg
							next.OCR.BaseURL = strings.TrimSpace(c.sdOCRURL.Peek())
							next.OCR.Model = strings.TrimSpace(c.sdOCRModel.Peek())
							next.OCR.APIKey = strings.TrimSpace(c.sdOCRKey.Peek())
							if next.OCR.Provider == "" {
								next.OCR.Provider = "openai-compatible"
							}
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if c.deps.OnSafeDeskConfigUpdated != nil {
								c.deps.OnSafeDeskConfigUpdated(next)
							}
							c.showToast("已保存 OCR 模型配置，文档与截图打码同步生效")
						}, s.Height(28))
					})
				})

				// Card 4: Local Encrypted Mapping Vault
				ui.Column().Style(
					s.Grow(9), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(18, 20), s.Gap(10), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				).Children(func() {
					ui.Row().Style(s.Height(26), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.Lock()).Style(s.Width(15), s.Height(15), s.TextColor(pal.emerald))
						ui.Text("本机加密保管箱").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					})
					ui.Row().Style(
						s.Padding(8, 10), s.Gap(8), s.Radius(7),
						s.Background(pal.emeraldBg), s.BorderWidth(1), s.BorderColor(pal.emeraldBorder),
						s.Align(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Box().Style(s.Width(7), s.Height(7), s.Radius(4), s.Background(pal.emerald), s.NoShrink(true))
						ui.Text(func() string {
							switch sdMemo.Get().vault.Backend {
							case "windows_dpapi":
								return "Windows 系统级加密保护"
							case "macos_keychain":
								return "macOS 钥匙串加密保护"
							default:
								return "本机加密保护"
							}
						}).Style(s.FontSize(11.5), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
					})
					ui.Column().Style(s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
						kv := func(k string, v func() string) {
							ui.Row().Style(s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
								ui.Text(k).Style(s.FontSize(12), s.TextColor(pal.inkSecondary), s.Grow(1))
								ui.Text(v).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
							})
						}
						kv("公司词库层", func() string { return fmt.Sprintf("%d 条", sdMemo.Get().vault.CompanyEntries) })
						kv("个人词库层", func() string { return fmt.Sprintf("%d 条", sdMemo.Get().vault.PersonalEntries) })
						kv("临时会话映射", func() string { return fmt.Sprintf("%d 条", sdMemo.Get().vault.RuntimeTokenCount) })
					})
					ui.Box().Style(s.Grow(1))
					wdButton("清空临时会话映射", false, func() {
						if err := c.deps.Service.ClearRuntimeTokens(); err != nil {
							c.showToast("清空失败: " + err.Error())
						} else {
							c.showToast("已清空临时会话映射（词典条目完好保留）")
						}
					}, s.Height(28), s.AlignSelf(s.Stretch))
				})
			})
		})
	})
}

func suggestedMirrorDir(workspaces []wd.Workspace) string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	candidates := []string{
		filepath.Join(home, "Documents", "方寸脱敏副本"),
		filepath.Join(home, "方寸脱敏副本"),
	}
	for _, cand := range candidates {
		absCand, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		conflict := false
		for _, ws := range workspaces {
			wsAbs, wErr := filepath.Abs(ws.RootPath)
			if wErr != nil {
				continue
			}
			lowCand := strings.ToLower(absCand)
			lowWS := strings.ToLower(wsAbs)
			sep := string(filepath.Separator)
			if lowCand == lowWS || strings.HasPrefix(lowCand+sep, lowWS+sep) {
				conflict = true
				break
			}
		}
		if !conflict {
			return absCand
		}
	}
	return filepath.Join(home, "方寸脱敏副本")
}

func (c *controller) renderSettingsMirrorTab() {
	if c.deps.Service == nil {
		return
	}
	if !c.sdDraftsLoaded {
		c.loadSafeDeskDrafts()
	}

	mirrorMemo := ui.NewMemoFunc(func() struct {
		cfg        wd.SafeDeskConfig
		st         wd.SafeMirrorStatus
		workspaces []wd.Workspace
	} {
		_ = c.svcRev.Get()
		return struct {
			cfg        wd.SafeDeskConfig
			st         wd.SafeMirrorStatus
			workspaces []wd.Workspace
		}{
			cfg:        c.deps.Service.SafeDeskConfig(),
			st:         c.deps.Service.SafeMirrorStatus(),
			workspaces: c.deps.Service.Workspaces(),
		}
	}, nil)

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Gap(4), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("脱敏副本文件夹与结果还原").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text("把你的工作文档自动脱敏复制到一个单独文件夹里，给豆包、Cursor 等 AI 工具直接打开使用，不会改动原文件。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})

			// Card 1: Safe Mirror Directory
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.FolderSync()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text("脱敏副本存放位置（只输出副本，绝不改原件）").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					wdToggle(func() bool { return mirrorMemo.Get().cfg.Mirror.Enabled }, nil, func() {
						next := mirrorMemo.Peek().cfg
						next.Mirror.Enabled = !next.Mirror.Enabled
						if root := strings.TrimSpace(c.sdMirrorRoot.Peek()); root != "" {
							next.Mirror.MirrorRoot = root
						}
						_ = c.deps.Service.UpdateSafeDeskConfig(next)
						if next.Mirror.Enabled {
							c.showToast("已开启脱敏副本自动同步")
						} else {
							c.showToast("已暂停脱敏副本同步")
						}
					})
				})

				ui.Row().Style(
					s.Padding(8, 12), s.Gap(8), s.Radius(7),
					s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Align(s.Center), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Icon(lucide.ArrowRightLeft()).Style(s.Width(13), s.Height(13), s.TextColor(pal.accent), s.NoShrink(true))
					ui.Text(func() string {
						workspaces := mirrorMemo.Get().workspaces
						srcSummary := "尚未添加工作目录（请先在文档台左侧添加）"
						if len(workspaces) == 1 {
							srcSummary = fmt.Sprintf("%s（%s）", workspaces[0].Name, workspaces[0].RootPath)
						} else if len(workspaces) > 1 {
							names := make([]string, 0, len(workspaces))
							for _, ws := range workspaces {
								names = append(names, ws.Name)
							}
							srcSummary = fmt.Sprintf("全部 %d 个工作目录（%s）", len(workspaces), strings.Join(names, "、"))
						}
						return "自动同步来源：" + srcSummary + " → 输出脱敏副本到下方独立文件夹"
					}).Style(s.FontSize(11.5), s.TextColor(pal.inkSecondary), s.Grow(1), s.MinWidth(0))
				})

				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.TextInput(c.sdMirrorRoot).
						Placeholder("填一个新的独立文件夹路径，例如 D:\\方寸脱敏副本（会自动创建）").
						Style(s.Grow(1), s.MinWidth(300), s.Height(32))
					wdButton("填入推荐位置", false, func() {
						if rec := suggestedMirrorDir(mirrorMemo.Peek().workspaces); rec != "" {
							c.sdMirrorRoot.Set(rec)
						}
					}, s.Height(32))
					wdButton("选择文件夹", false, func() {
						c.pickMirrorDirectory()
					}, s.Height(32))
					wdButtonDyn(func() string {
						st := mirrorMemo.Get().st
						if st.Migrating {
							return "迁移中…"
						}
						if st.Syncing {
							if st.Paused {
								return "已暂停"
							}
							if st.TotalDocs > 0 {
								return fmt.Sprintf("同步中 %d/%d…", st.ProcessedDocs, st.TotalDocs)
							}
							return "同步中…"
						}
						return "保存并同步"
					}, func() bool {
						st := mirrorMemo.Get().st
						return !st.Syncing && !st.Migrating
					}, nil, func() {
						m := mirrorMemo.Peek()
						if m.st.Migrating {
							c.showToast("正在迁移副本文件夹，请稍候…")
							return
						}
						if m.st.Syncing {
							c.showToast("正在同步脱敏副本中，可在下方暂停或取消")
							return
						}
						next := m.cfg
						next.Mirror.MirrorRoot = strings.TrimSpace(c.sdMirrorRoot.Peek())
						next.Mirror.Enabled = true
						_ = c.deps.Service.UpdateSafeDeskConfig(next)
						after := c.deps.Service.SafeMirrorStatus()
						if after.LastError != "" {
							c.showToast("无法同步：" + after.LastError)
						} else {
							c.showToast("已开始同步脱敏副本，可在下方查看实时进度")
						}
					}, s.Height(32))
				})

				// Include Images via OCR toggle
				ui.Row().Style(
					s.Padding(8, 0), s.Gap(12), s.Align(s.Center),
					s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
						ui.Text("同时对图片自动打码并同步").Style(s.FontSize(12.5), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary))
						ui.Text("关闭时会跳过图片和扫描件，并在「_跳过清单.txt」里列出；开启后会先给图片敏感处打码，再放进副本文件夹。").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
					})
					wdToggle(func() bool { return mirrorMemo.Get().cfg.Mirror.IncludeImagesOCR }, nil, func() {
						next := mirrorMemo.Peek().cfg
						next.Mirror.IncludeImagesOCR = !next.Mirror.IncludeImagesOCR
						_ = c.deps.Service.UpdateSafeDeskConfig(next)
					})
				})

				// Live Sync / Migration Progress or Idle Status strip
				ui.Dynamic(func() {
					st := mirrorMemo.Get().st
					if st.Migrating {
						ui.Row().Style(
							s.Padding(12, 14), s.Gap(10), s.Radius(8),
							s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accent),
							s.Align(s.Center), s.AlignSelf(s.Stretch),
						).Children(func() {
							mygoui.Spinner(14, pal.accent)
							stage := st.CurrentStage
							if stage == "" {
								stage = "正在迁移脱敏副本文件夹，请稍候…"
							}
							ui.Text(stage).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true))
						})
					} else if st.Syncing {
						pct := 0
						if st.TotalDocs > 0 {
							pct = st.ProcessedDocs * 100 / st.TotalDocs
							if pct > 100 {
								pct = 100
							}
						}
						elapsedStr := ""
						if st.StartedAt > 0 {
							if sec := time.Now().Unix() - st.StartedAt; sec >= 1 {
								elapsedStr = fmt.Sprintf(" · 已用 %ds", sec)
							}
						}
						panelBg, panelBorder, dotCol := pal.accentBg, pal.accent, pal.accent
						if st.Paused {
							panelBg, panelBorder, dotCol = pal.amberBg, pal.amber, pal.amber
						}
						ui.Column().Style(
							s.Padding(12, 14), s.Gap(8), s.Radius(8),
							s.Background(panelBg), s.BorderWidth(1), s.BorderColor(panelBorder), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Row().Style(s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
								if st.Paused {
									ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(dotCol), s.NoShrink(true))
								} else {
									mygoui.Spinner(14, dotCol)
								}
								var header string
								if st.Paused {
									header = fmt.Sprintf("已暂停同步（%d / %d 份）%s", st.ProcessedDocs, st.TotalDocs, elapsedStr)
								} else if st.TotalDocs > 0 {
									header = fmt.Sprintf("正在同步脱敏副本（%d / %d 份）%s", st.ProcessedDocs, st.TotalDocs, elapsedStr)
								} else {
									header = "正在清点待同步文档…" + elapsedStr
								}
								ui.Text(header).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
								ui.Text(fmt.Sprintf("%d%%", pct)).Style(s.Font(mygoui.MonoFont), s.FontSize(12), s.FontWeight(s.Bold), s.TextColor(dotCol), s.NoShrink(true))
								if st.Paused {
									wdButton("继续", true, func() { c.deps.Service.ResumeMirrorSync() }, s.Height(26))
								} else {
									wdButton("暂停", false, func() { c.deps.Service.PauseMirrorSync() }, s.Height(26))
								}
								wdButton("取消", false, func() {
									if c.deps.Service.CancelMirrorSync() {
										c.showToast("已取消同步（已完成的文件会保留复用）")
									}
								}, s.Height(26))
							})

							ui.ProgressBar(float64(max(pct, 4)) / 100.0).Style(s.Width(s.Fill), s.Height(6))

							subParts := []string{
								fmt.Sprintf("已生成副本 %d 份", st.SyncedCount),
								fmt.Sprintf("跳过 %d 份", st.SkippedCount),
							}
							if st.CurrentFile != "" {
								cur := "当前：" + st.CurrentFile
								if st.CurrentStage != "" {
									cur += "（" + st.CurrentStage + "）"
								}
								subParts = append(subParts, cur)
							} else if st.CurrentStage != "" {
								subParts = append(subParts, st.CurrentStage)
							}
							ui.Text(strings.Join(subParts, " · ")).Style(s.FontSize(11.5), s.TextColor(pal.inkSecondary), s.NoWrap(true), s.Ellipsis("…"))
						})
					} else {
						lastSync := "尚未同步"
						if st.LastSyncAt > 0 {
							lastSync = time.Unix(st.LastSyncAt, 0).Format("15:04:05")
						}
						ui.Row().Style(
							s.Padding(10, 12), s.Gap(8), s.Radius(8),
							s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Text(fmt.Sprintf("已生成副本 %d 份 · 已跳过 %d 份 · 最近同步 %s", st.SyncedCount, st.SkippedCount, lastSync)).
								Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
							if st.MirrorRoot != "" {
								wdButton("迁移位置…", false, func() { c.migrateMirrorDirectory() }, s.Height(26))
								if c.deps.OpenWithSystem != nil {
									root := st.MirrorRoot
									wdButton("打开副本文件夹", false, func() { c.deps.OpenWithSystem(root) }, s.Height(26))
									skipFile := filepath.Join(root, wd.MirrorSkipListFile)
									wdButton("查看跳过清单", false, func() { c.deps.OpenWithSystem(skipFile) }, s.Height(26))
								}
							}
						})
					}
					if st.LastError != "" {
						ui.Text("提示：" + st.LastError).Style(s.FontSize(11.5), s.TextColor(pal.crimson))
					}
				})
			})

			// Card 2: 00_AI输出还原区
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.RotateCcw()).Style(s.Width(15), s.Height(15), s.TextColor(pal.emerald))
					ui.Text("AI 改完文件自动还原").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					wdToggle(func() bool { return mirrorMemo.Get().cfg.Mirror.AutoRestoreInbox }, nil, func() {
						next := mirrorMemo.Peek().cfg
						next.Mirror.AutoRestoreInbox = !next.Mirror.AutoRestoreInbox
						_ = c.deps.Service.UpdateSafeDeskConfig(next)
					})
				})
				ui.Text("把 AI 改好的脱敏文件放进「00_AI输出还原区」，会自动把代号变回真实名称，保存到「_已还原」目录，不覆盖原文件。").
					Style(s.FontSize(12), s.TextColor(pal.inkMuted))

				ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Wrap(true), s.AlignSelf(s.Stretch)).Children(func() {
					hasRestoreDir := ui.NewMemo(func() bool { return mirrorMemo.Get().st.RestoreZoneDir != "" && c.deps.OpenWithSystem != nil })
					ui.Show(hasRestoreDir, func() {
						wdButton("打开还原投入区", false, func() {
							dir := mirrorMemo.Peek().st.RestoreZoneDir
							_ = os.MkdirAll(dir, 0o755)
							c.deps.OpenWithSystem(dir)
						}, s.Height(28))
						wdButton("打开 _已还原 目录", false, func() {
							out := filepath.Join(mirrorMemo.Peek().st.RestoreZoneDir, wd.RestoredOutputSubdir)
							_ = os.MkdirAll(out, 0o755)
							c.deps.OpenWithSystem(out)
						}, s.Height(28))
					})
					wdButton("立即扫描还原", false, func() {
						go func() {
							reps, err := c.deps.Service.ProcessRestoreInboxOnce()
							if err != nil {
								c.showToast("还原失败: " + err.Error())
							} else if len(reps) == 0 {
								c.showToast("还原区暂无待处理文件")
							} else {
								c.showToast(fmt.Sprintf("已自动还原 %d 份正式文件", len(reps)))
							}
						}()
					}, s.Height(28))
					wdButton("选择文件一键还原…", true, func() {
						c.pickAndRestoreSingleFile()
					}, s.Height(28))
				})
			})
		})
	})
}

func (c *controller) renderSettingsComplianceTab() {
	if c.deps.Service == nil {
		return
	}

	sumMemo := ui.NewMemoFunc(func() wd.ComplianceSummary {
		_ = c.svcRev.Get()
		_ = c.auditRev.Get()
		return c.deps.Service.ComplianceSummary()
	}, nil)

	// Virtualized table removes the old 80-row truncation cap cleanly (loads up to 1000 rows!).
	logsMemo := ui.NewMemoFunc(func() []wd.ComplianceLogEntry {
		_ = c.svcRev.Get()
		_ = c.auditRev.Get()
		logs := c.deps.Service.ComplianceLogs(1000)
		order := c.complianceSort.Get()
		if order.Column != "" {
			sort.SliceStable(logs, func(i, j int) bool {
				a, b := logs[i], logs[j]
				var less bool
				switch order.Column {
				case "time":
					less = a.Timestamp < b.Timestamp
				case "channel":
					less = wd.ComplianceChannelLabel(a.Channel) < wd.ComplianceChannelLabel(b.Channel)
				case "target":
					less = strings.ToLower(a.TargetName) < strings.ToLower(b.TargetName)
				case "hits":
					less = a.HitTotal < b.HitTotal
				case "status":
					less = a.AuditStatus < b.AuditStatus
				default:
					return false
				}
				if order.Descending {
					return !less
				}
				return less
			})
		}
		return logs
	}, nil)

	ui.Column().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Padding(22, 28, 20, 28), s.Gap(16), s.Background(pal.listBg),
	).Children(func() {
		ui.Row().Style(s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
				ui.Text("脱敏安全记录").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text("记录每次脱敏、还原、打码和自动拦截情况；只保留统计与检查结果，绝不存任何敏感原文").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})
			wdButton("导出 CSV 报表", false, func() { c.exportComplianceReport("csv") }, s.Height(28))
			wdButton("导出 JSON 报表", true, func() { c.exportComplianceReport("json") }, s.Height(28))
		})

		// 4 Equal-Height KPI Cards
		ui.Row().Style(s.Gap(12), s.Align(s.Stretch), s.AlignSelf(s.Stretch), s.NoShrink(true)).Children(func() {
			kpi := func(title string, val func() string, sub func() string, col s.Color) {
				ui.Column().Style(
					s.Grow(1), s.MinWidth(0), s.AlignSelf(s.Stretch),
					s.Padding(14, 16), s.Gap(4), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				).Children(func() {
					ui.Text(title).Style(s.FontSize(11.5), s.TextColor(pal.inkMuted), s.NoWrap(true))
					ui.Text(val).Style(s.Font(mygoui.MonoFont), s.FontSize(22), s.FontWeight(s.Bold), s.TextColor(col), s.NoWrap(true))
					ui.Text(sub).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
				})
			}
			kpi("处理总次数", func() string { return fmt.Sprintf("%d", sumMemo.Get().TotalEvents) }, func() string { return "所有入口统一记录" }, pal.inkPrimary)
			kpi("安全复查通过", func() string { return fmt.Sprintf("%d", sumMemo.Get().PassedEvents) }, func() string { return "复查确认无原文残留" }, pal.emerald)
			kpi("风险拦截", func() string { return fmt.Sprintf("%d", sumMemo.Get().BlockedEvents) }, func() string { return "异常时已阻止外发" }, pal.crimson)
			kpi("累计保护敏感项", func() string { return fmt.Sprintf("%d", sumMemo.Get().TotalRedactedHits) }, func() string {
				return fmt.Sprintf("清理隐藏信息 %d 项", sumMemo.Get().TotalScrubbedMeta)
			}, pal.accent)
		})

		// Virtualized Sortable Log Table Card (no 80-row truncation!)
		ui.Column().Style(
			s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
			s.Radius(10), s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
			s.Overflow(s.Clip), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(
				s.Padding(12, 16), s.Align(s.Center),
				s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true),
			).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("安全记录明细（%d 条）", len(logsMemo.Get()))
				}).Style(s.FontSize(13.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary))
			})

			hasLogs := ui.NewMemo(func() bool { return len(logsMemo.Get()) > 0 })
			ui.Show(hasLogs, func() {
				cols := []ui.TableColumn{
					{Title: "时间", ID: "time", Width: 118, Sortable: true},
					{Title: "入口渠道", ID: "channel", Width: 110, Sortable: true},
					{Title: "对象与说明", ID: "target", MinWidth: 220, Sortable: true},
					{Title: "脱敏数", ID: "hits", Width: 80, Sortable: true, Align: s.End},
					{Title: "复查结果", ID: "status", Width: 100, Sortable: true, Align: s.Center},
				}
				ui.Table(logsMemo, func(it wd.ComplianceLogEntry) string { return it.ID }, cols, func(item wd.ComplianceLogEntry, col int) {
					switch col {
					case 0:
						ui.Text(time.Unix(item.Timestamp, 0).Format("01-02 15:04:05")).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
					case 1:
						ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(pal.accentBg), s.Align(s.Center)).Children(func() {
							ui.Text(wd.ComplianceChannelLabel(item.Channel)).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
						})
					case 2:
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(item.TargetName).Style(s.FontSize(12), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
							if item.Reason != "" {
								ui.Text(item.Reason).Style(s.FontSize(10.5), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							}
						})
					case 3:
						if item.HitTotal > 0 {
							ui.Text(fmt.Sprintf("%d 处", item.HitTotal)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
						} else {
							ui.Text("—").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
						}
					case 4:
						stBg, stFg, stTxt := pal.emeraldBg, pal.emerald, "检查通过"
						if item.AuditStatus == "blocked" {
							stBg, stFg, stTxt = pal.crimsonBg, pal.crimson, "已安全拦截"
						} else if item.AuditStatus == "skipped" {
							stBg, stFg, stTxt = pal.amberBg, pal.amber, "已跳过"
						}
						ui.Row().Style(s.Height(20), s.Padding(0, 7), s.Radius(4), s.Background(stBg), s.Align(s.Center)).Children(func() {
							ui.Text(stTxt).Style(s.FontSize(10.5), s.FontWeight(s.Semibold), s.TextColor(stFg), s.NoWrap(true))
						})
					}
				}).
					Sort(c.complianceSort).
					RowHeight(42).
					RowLabel(func(it wd.ComplianceLogEntry) string { return it.TargetName }).
					Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
			}, func() {
				ui.Row().Style(s.Padding(28, 20), s.Align(s.Center), s.Justify(s.Center), s.Grow(1), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Text("暂无记录；使用右键脱敏复制、快捷键安全粘贴、打码截图或脱敏副本后会自动记录在这里。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
				})
			})
		})
	})
}

func (c *controller) pickMirrorDirectory() {
	win := c.currentWindow()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else {
			paths, dErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    win,
				Title:     "选择脱敏副本存放文件夹（需独立于原工作目录）",
				Directory: true,
			})
			err = dErr
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		c.post(func() {
			c.sdMirrorRoot.Set(chosen)
		})
	}()
}

func (c *controller) migrateMirrorDirectory() {
	if c.deps.Service == nil {
		return
	}
	win := c.currentWindow()
	go func() {
		var chosen string
		var err error
		if c.deps.PickDirectory != nil {
			chosen, err = c.deps.PickDirectory()
		} else {
			paths, dErr := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent:    win,
				Title:     "选择脱敏副本迁移目标文件夹（独立于原工作目录）",
				Directory: true,
			})
			err = dErr
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if err != nil || strings.TrimSpace(chosen) == "" {
			return
		}
		moved, mErr := c.deps.Service.MigrateSafeMirrorRoot(chosen)
		if mErr != nil {
			c.showToast("迁移失败：" + mErr.Error())
			return
		}
		c.post(func() {
			c.sdMirrorRoot.Set(chosen)
			c.showToast(fmt.Sprintf("已迁移脱敏副本至 %s（共移动 %d 份文件）", filepath.Base(chosen), moved))
		})
	}()
}

func (c *controller) pickAndRestoreSingleFile() {
	win := c.currentWindow()
	go func() {
		var chosen string
		if c.deps.PickFile != nil {
			chosen, _ = c.deps.PickFile("选择 AI 输出的脱敏文件进行还原", nil)
		} else {
			paths, _ := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent: win,
				Title:  "选择 AI 输出的脱敏文件进行还原",
			})
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if strings.TrimSpace(chosen) == "" || c.deps.Service == nil {
			return
		}
		outDir := filepath.Join(filepath.Dir(chosen), wd.RestoredOutputSubdir)
		rep, err := c.deps.Service.RestoreFileToDir(chosen, outDir, "restore_zone")
		if err != nil {
			c.showToast("还原失败: " + err.Error())
			return
		}
		c.showToast(fmt.Sprintf("已还原 %d 处 → %s", rep.RestoredTokens, rep.OutputName))
		if c.deps.RevealInExplorer != nil {
			_ = c.deps.RevealInExplorer(rep.OutputPath)
		}
	}()
}

func (c *controller) importEnterprisePackDialog() {
	win := c.currentWindow()
	go func() {
		var chosen string
		if c.deps.PickFile != nil {
			chosen, _ = c.deps.PickFile("导入企业配置包（JSON / CSV 词库）", []string{"json", "csv"})
		} else {
			paths, _ := mygo.Dialog.Open(mygo.OpenDialogOptions{
				Parent: win,
				Title:  "导入企业配置包（JSON / CSV 词库）",
			})
			if len(paths) > 0 {
				chosen = paths[0]
			}
		}
		if strings.TrimSpace(chosen) == "" || c.deps.Service == nil {
			return
		}
		raw, err := os.ReadFile(chosen)
		if err != nil {
			c.showToast("读取配置包失败: " + err.Error())
			return
		}
		res, err := c.deps.Service.ImportEnterprisePack(raw, false)
		if err != nil {
			c.showToast("导入失败: " + err.Error())
			return
		}
		c.post(func() {
			c.sdDraftsLoaded = false
			c.loadSafeDeskDrafts()
			c.showToast(fmt.Sprintf("已导入 %d 条公司词条（规则=%t · OCR=%t）", res.ImportedEntries, res.AppliedRules, res.AppliedOCR))
		})
	}()
}

func (c *controller) exportEnterprisePackDialog() {
	win := c.currentWindow()
	go func() {
		if c.deps.Service == nil {
			return
		}
		data, err := c.deps.Service.ExportEnterprisePackJSON("企业脱敏配置包", true, true)
		if err != nil {
			c.showToast("导出失败: " + err.Error())
			return
		}
		var dst string
		defaultName := fmt.Sprintf("fancun-enterprise-pack-%s.json", time.Now().Format("20060102"))
		if c.deps.SaveFile != nil {
			dst, _ = c.deps.SaveFile("导出企业配置包（不含 API Key）", defaultName)
		} else {
			dst, _ = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       "导出企业配置包（不含 API Key）",
				DefaultPath: defaultName,
			})
		}
		if strings.TrimSpace(dst) == "" {
			return
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			c.showToast("保存失败: " + err.Error())
			return
		}
		c.showToast("已导出企业配置包：" + filepath.Base(dst))
	}()
}

func (c *controller) exportComplianceReport(format string) {
	win := c.currentWindow()
	go func() {
		if c.deps.Service == nil {
			return
		}
		var (
			data        []byte
			err         error
			defaultName string
		)
		if format == "json" {
			data, err = c.deps.Service.ExportComplianceLogsJSON()
			defaultName = fmt.Sprintf("fancun-compliance-%s.json", time.Now().Format("20060102"))
		} else {
			data, err = c.deps.Service.ExportComplianceLogsCSV()
			defaultName = fmt.Sprintf("fancun-compliance-%s.csv", time.Now().Format("20060102"))
		}
		if err != nil {
			c.showToast("导出报表失败: " + err.Error())
			return
		}
		var dst string
		if c.deps.SaveFile != nil {
			dst, _ = c.deps.SaveFile("导出脱敏安全记录报表", defaultName)
		} else {
			dst, _ = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       "导出脱敏安全记录报表",
				DefaultPath: defaultName,
			})
		}
		if strings.TrimSpace(dst) == "" {
			return
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			c.showToast("保存报表失败: " + err.Error())
			return
		}
		c.showToast("已导出安全记录报表：" + filepath.Base(dst))
	}()
}
