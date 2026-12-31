package workdocsui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/theme"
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
	c.sdPasteHKDraft = cfg.SafePasteHotkey
	c.sdRestoreHKDraft = cfg.SafeRestoreHotkey
	c.sdShotHKDraft = cfg.ScreenshotHotkey
	c.sdOCRProviderDraft = cfg.OCR.Provider
	c.sdOCRURLDraft = cfg.OCR.BaseURL
	c.sdOCRModelDraft = cfg.OCR.Model
	c.sdOCRKeyDraft = cfg.OCR.APIKey
	c.sdMirrorRootDraft = cfg.Mirror.MirrorRoot
	c.sdDraftsLoaded = true
}

func (c *controller) renderSettingsSafeDeskTab(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	if !c.sdDraftsLoaded {
		c.loadSafeDeskDrafts()
	}
	cfg := c.deps.Service.SafeDeskConfig()
	vault := c.deps.Service.VaultStatus()
	ctxMenu := wd.QuerySafeContextMenuStatus()
	var hkStatuses []wd.HotkeyBindStatus
	if c.deps.QueryHotkeyStatuses != nil {
		hkStatuses = c.deps.QueryHotkeyStatuses()
	}

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			// Header
			ui.Row(ctx).Gap(12).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(ctx, "脱敏入口与打码截图").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
					ui.Text(ctx, "统一管理右键脱敏复制、悬浮投递角、全局安全热键、自动打码截图与公司自建 OCR 模型").FontSize(12).TextColor(pal.inkMuted)
				})
				if c.deps.TriggerScreenshot != nil {
					if obsidianButton(ctx.Key("sd-shot-now"), "立即打码截图", true).Height(30).Clicked() {
						c.deps.TriggerScreenshot()
					}
				}
			})

			// Row 1: Two equal-height cards — Zero-Switch Entrypoints (left) + Global Hotkeys (right)
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				// Card 1: Zero-Switch Entrypoints (Screenshot, Quick Drop, Context Menu)
				ui.Column(ctx).
					Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Zap()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "零切换脱敏入口").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						})

						// Row: Screenshot Auto Redact
						ui.Row(ctx).Padding(10, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(ctx, "截图自动脱敏打码（统一词库 + OCR）").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
								ui.Text(ctx, "截图后自动用全局敏感词、凭证规则与本地 AI 对图像精准打码，OCR 失败则拦截原图").FontSize(11).TextColor(pal.inkMuted)
							})
							if obsidianToggle(ctx.Key("sd-shot-redact-sw"), cfg.ScreenshotAutoRedact, false).Clicked() {
								next := cfg
								next.ScreenshotAutoRedact = !next.ScreenshotAutoRedact
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
							}
						})

						// Row: Floating Quick Drop
						if c.deps.ToggleQuickDrop != nil {
							ui.Row(ctx).Padding(10, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
								ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Text(ctx, "桌面悬浮投递角（Quick Drop）").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
									ui.Text(ctx, "置顶小浮窗，一键选择/拖入文件脱敏并写入剪贴板，或切还原模式输出正式版").FontSize(11).TextColor(pal.inkMuted)
								})
								if obsidianButton(ctx.Key("sd-qd-open"), "打开投递角", false).Height(28).Clicked() {
									c.deps.ToggleQuickDrop(true)
								}
							})
						}

						// Row: Windows Explorer Context Menu
						if runtime.GOOS == "windows" {
							ui.Row(ctx).Padding(10, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
								ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
									ui.Row(ctx).Gap(7).AlignItems(ui.Center).Children(func() {
										ui.Text(ctx, "资源管理器右键「脱敏并复制文件」").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary).SingleLine()
										if ctxMenu.Registered {
											ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).AlignItems(ui.Center).Shrink(0).Children(func() {
												ui.Text(ctx, "已注册").FontSize(10).FontWeight(600).TextColor(pal.emerald).SingleLine()
											})
										}
									})
									ui.Text(ctx, "右键任意文档/图片脱敏写入剪贴板，切到豆包/DeepSeek/Kimi 直接 Ctrl+V 上传").FontSize(11).TextColor(pal.inkMuted)
								})
								if ctxMenu.Registered {
									if obsidianButton(ctx.Key("sd-ctx-unreg"), "移除右键", false).Height(28).Clicked() {
										if err := wd.UnregisterSafeContextMenu(); err != nil {
											c.showToast("移除失败: " + err.Error())
										} else {
											c.showToast("已移除资源管理器右键菜单")
										}
									}
								} else {
									if obsidianButton(ctx.Key("sd-ctx-reg"), "一键注册", true).Height(28).Clicked() {
										if err := wd.RegisterSafeContextMenu("", ""); err != nil {
											c.showToast("注册失败: " + err.Error())
										} else {
											c.showToast("已注册右键「方寸安全：脱敏并复制文件」")
										}
									}
								}
							})
						}
					})

				// Card 2: Global Text Safe Paste & Restore Hotkeys
				ui.Column(ctx).
					Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Keyboard()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "全局文字安全热键").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
							if obsidianToggle(ctx.Key("sd-hk-sw"), cfg.HotkeysEnabled, false).Clicked() {
								next := cfg
								next.HotkeysEnabled = !next.HotkeysEnabled
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
							}
						})

						ui.Text(ctx, "默认沿用 Ctrl+Shift+V（安全粘贴）与 Ctrl+Shift+R（还原粘贴）；若与浏览器强制刷新冲突可自定义或一键切至 Alt+Shift。").
							FontSize(11).TextColor(pal.inkMuted)

						hkInputRow := func(key, label string, val *string, placeholder string) {
							ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
								ui.Text(ctx, label).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Width(104).Shrink(0).SingleLine()
								inp := field.Input(ctx.Key(key), val, field.InputProps{
									Size:        theme.Small,
									Placeholder: placeholder,
								}).Grow(1).MinWidth(0)
								if inp.Changed() {
									c.invalidate()
								}
							})
						}
						hkInputRow("sd-hk-paste", "安全粘贴脱敏", &c.sdPasteHKDraft, "Ctrl+Shift+V")
						hkInputRow("sd-hk-restore", "一键还原粘贴", &c.sdRestoreHKDraft, "Ctrl+Shift+R")
						if c.deps.TriggerScreenshot != nil {
							hkInputRow("sd-hk-shot", "自动打码截图", &c.sdShotHKDraft, "Ctrl+Shift+A")
						}

						// Live conflict diagnostics
						for _, st := range hkStatuses {
							if st.ConflictError != "" {
								ui.Row(ctx.Key("sd-hk-err-"+st.ID)).Padding(6, 10).Gap(6).Radius(6).Background(pal.crimsonBg).Border(1, pal.crimsonBorder).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
									ui.Icon(ctx, lucide.AlertTriangle()).Size(13, 13).TextColor(pal.crimson)
									ui.Text(ctx, fmt.Sprintf("%s (%s): %s", st.Label, st.Combo, st.ConflictError)).FontSize(11).TextColor(pal.crimson).Grow(1).MinWidth(0)
								})
							}
						}

						ui.Box(ctx).Grow(1)
						ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							if obsidianButton(ctx.Key("sd-hk-alt"), "改用 Alt+Shift 避冲突", false).Height(28).Clicked() {
								c.sdPasteHKDraft = "Alt+Shift+V"
								c.sdRestoreHKDraft = "Alt+Shift+R"
								next := cfg
								next.SafePasteHotkey = c.sdPasteHKDraft
								next.SafeRestoreHotkey = c.sdRestoreHKDraft
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
								c.showToast("已切换至 Alt+Shift+V / Alt+Shift+R")
							}
							ui.Box(ctx).Grow(1)
							if obsidianButton(ctx.Key("sd-hk-save"), "保存热键", true).Height(28).Clicked() {
								next := cfg
								next.SafePasteHotkey = strings.TrimSpace(c.sdPasteHKDraft)
								next.SafeRestoreHotkey = strings.TrimSpace(c.sdRestoreHKDraft)
								next.ScreenshotHotkey = strings.TrimSpace(c.sdShotHKDraft)
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
								c.showToast("已保存并重新绑定全局热键")
							}
						})
					})
			})

			// Row 2: Company Intranet OCR Model Config + Encrypted Vault Status (equal-height row)
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				// Card 3: Company OCR Model Configuration
				ui.Column(ctx).
					Grow(13).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.ScanText()).Size(15, 15).TextColor(pal.accent)
							ui.Text(ctx, "自建 / 外部 OCR 模型（打码截图 & 图片脱敏共用）").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
							if obsidianToggle(ctx.Key("sd-ocr-sw"), cfg.OCR.Enabled, false).Clicked() {
								next := cfg
								next.OCR.Enabled = !next.OCR.Enabled
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
							}
						})
						ui.Text(ctx, "配置公司内网自建 OCR（支持 OpenAI 兼容视觉接口或 Ollama），也可通过「企业配置包」一键导入；绝不内置在开源代码中。").
							FontSize(11).TextColor(pal.inkMuted)

						ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "接口地址").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Width(76).Shrink(0)
							inp := field.Input(ctx.Key("sd-ocr-url"), &c.sdOCRURLDraft, field.InputProps{
								Size:        theme.Small,
								Placeholder: "例如 http://intranet-ocr.local:8000/v1",
							}).Grow(1).MinWidth(0)
							if inp.Changed() {
								c.invalidate()
							}
						})
						ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "模型名称").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Width(76).Shrink(0)
							inp := field.Input(ctx.Key("sd-ocr-model"), &c.sdOCRModelDraft, field.InputProps{
								Size:        theme.Small,
								Placeholder: "例如 paddleocr-vl / qwen-vl-ocr",
							}).Grow(1).MinWidth(0)
							if inp.Changed() {
								c.invalidate()
							}
						})
						ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "API Key").FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Width(76).Shrink(0)
							inp := field.Input(ctx.Key("sd-ocr-key"), &c.sdOCRKeyDraft, field.InputProps{
								Size:        theme.Small,
								Placeholder: "可选（内网免鉴权可留空，导出配置包时默认剥离）",
							}).Grow(1).MinWidth(0)
							if inp.Changed() {
								c.invalidate()
							}
						})

						ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "未开启时回退本机 RapidOCR；断网且无法获取坐标时严格 Fail-Closed 拦截").FontSize(11).TextColor(pal.inkMuted).Grow(1).MinWidth(0)
							if obsidianButton(ctx.Key("sd-ocr-save"), "保存 OCR 配置", true).Height(28).Clicked() {
								next := cfg
								next.OCR.BaseURL = strings.TrimSpace(c.sdOCRURLDraft)
								next.OCR.Model = strings.TrimSpace(c.sdOCRModelDraft)
								next.OCR.APIKey = strings.TrimSpace(c.sdOCRKeyDraft)
								if next.OCR.Provider == "" {
									next.OCR.Provider = "openai-compatible"
								}
								_ = c.deps.Service.UpdateSafeDeskConfig(next)
								if c.deps.OnSafeDeskConfigUpdated != nil {
									c.deps.OnSafeDeskConfigUpdated(next)
								}
								c.showToast("已保存 OCR 模型配置，文档与截图打码同步生效")
							}
						})
					})

				// Card 4: Local Encrypted Mapping Vault
				ui.Column(ctx).
					Grow(9).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(26).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Lock()).Size(15, 15).TextColor(pal.emerald)
							ui.Text(ctx, "本地加密映射库").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						})
						backendLabel := "本地 AES-256-GCM"
						switch vault.Backend {
						case "windows_dpapi":
							backendLabel = "Windows DPAPI + AES-256-GCM"
						case "macos_keychain":
							backendLabel = "macOS Keychain + AES-256-GCM"
						}
						ui.Row(ctx).Padding(8, 10).Gap(8).Radius(7).Background(pal.emeraldBg).Border(1, pal.emeraldBorder).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Box(ctx).Size(7, 7).Radius(4).Background(pal.emerald).Shrink(0)
							ui.Text(ctx, backendLabel).FontSize(11.5).FontWeight(600).TextColor(pal.emerald).SingleLine()
						})
						ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
							kv := func(k, v string) {
								ui.Row(ctx).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
									ui.Text(ctx, k).FontSize(12).TextColor(pal.inkSecondary).Grow(1)
									ui.Text(ctx, v).Font(mygoui.MonoFont).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary)
								})
							}
							kv("公司词库层", fmt.Sprintf("%d 条", vault.CompanyEntries))
							kv("个人词库层", fmt.Sprintf("%d 条", vault.PersonalEntries))
							kv("临时会话映射", fmt.Sprintf("%d 条", vault.RuntimeTokenCount))
						})
						ui.Box(ctx).Grow(1)
						if obsidianButton(ctx.Key("sd-vault-clear"), "清空临时会话映射", false).Height(28).AlignSelf(ui.Stretch).Clicked() {
							if err := c.deps.Service.ClearRuntimeTokens(); err != nil {
								c.showToast("清空失败: " + err.Error())
							} else {
								c.showToast("已清空临时会话映射（词典条目完好保留）")
							}
						}
					})
			})
		})
	})
}

func (c *controller) renderSettingsMirrorTab(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	if !c.sdDraftsLoaded {
		c.loadSafeDeskDrafts()
	}
	cfg := c.deps.Service.SafeDeskConfig()
	st := c.deps.Service.SafeMirrorStatus()

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "零驱动安全镜像与 AI 输出还原区").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
				ui.Text(ctx, "纯用户态实体安全视图文件夹，零内核驱动、免管理员权限；Cursor / 豆包桌面 / 任意工具均可直接读取脱敏副本").FontSize(12).TextColor(pal.inkMuted)
			})

			// Card 1: Safe Mirror Directory
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.FolderSync()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, "实体安全镜像目录（单向 Fail-Closed 增量同步）").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if obsidianToggle(ctx.Key("mirror-enable-sw"), cfg.Mirror.Enabled, false).Clicked() {
							next := cfg
							next.Mirror.Enabled = !next.Mirror.Enabled
							if strings.TrimSpace(c.sdMirrorRootDraft) != "" {
								next.Mirror.MirrorRoot = strings.TrimSpace(c.sdMirrorRootDraft)
							}
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							if next.Mirror.Enabled {
								c.showToast("已启动安全镜像目录同步")
							} else {
								c.showToast("已暂停安全镜像目录同步")
							}
						}
					})

					ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						inp := field.Input(ctx.Key("mirror-root-inp"), &c.sdMirrorRootDraft, field.InputProps{
							Size:        theme.Middle,
							Placeholder: "选择独立目录，例如 D:\\工作文档_AI安全视图（不可位于源工作区内部）",
						}).Grow(1).MinWidth(0)
						if inp.Changed() {
							c.invalidate()
						}
						if obsidianButton(ctx.Key("mirror-pick-dir"), "选择目录", false).Height(32).Clicked() {
							c.pickMirrorDirectory()
						}
						if obsidianButton(ctx.Key("mirror-save-sync"), "保存并立即同步", true).Height(32).Clicked() {
							next := cfg
							next.Mirror.MirrorRoot = strings.TrimSpace(c.sdMirrorRootDraft)
							next.Mirror.Enabled = true
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
							go func() {
								res, err := c.deps.Service.SyncSafeMirrorOnce()
								if err != nil {
									c.showToast("镜像同步失败: " + err.Error())
								} else {
									c.showToast(fmt.Sprintf("安全镜像已同步 %d 份 · 安全跳过 %d 份", res.SyncedCount, res.SkippedCount))
								}
							}()
						}
					})

					// Include Images via OCR toggle
					ui.Row(ctx).Padding(8, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(ctx, "图片经公司 OCR 打码后同步入安全视图").FontSize(12.5).FontWeight(500).TextColor(pal.inkPrimary)
							ui.Text(ctx, "关闭时所有图片与扫描件严格跳过并写入 _跳过清单.txt；开启后仅 OCR 视觉打码通过的图片才会被镜像").FontSize(11).TextColor(pal.inkMuted)
						})
						if obsidianToggle(ctx.Key("mirror-img-ocr-sw"), cfg.Mirror.IncludeImagesOCR, false).Clicked() {
							next := cfg
							next.Mirror.IncludeImagesOCR = !next.Mirror.IncludeImagesOCR
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
						}
					})

					// Status strip
					lastSync := "尚未同步"
					if st.LastSyncAt > 0 {
						lastSync = time.Unix(st.LastSyncAt, 0).Format("15:04:05")
					}
					ui.Row(ctx).Padding(10, 12).Gap(12).Radius(8).Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, fmt.Sprintf("已镜像 %d 份 · 安全跳过 %d 份 · 最近同步 %s", st.SyncedCount, st.SkippedCount, lastSync)).
							FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if st.MirrorRoot != "" && c.deps.OpenWithSystem != nil {
							if obsidianButton(ctx.Key("mirror-open-dir"), "打开安全视图", false).Height(26).Clicked() {
								c.deps.OpenWithSystem(st.MirrorRoot)
							}
							skipFile := filepath.Join(st.MirrorRoot, wd.MirrorSkipListFile)
							if obsidianButton(ctx.Key("mirror-open-skip"), "查看跳过清单", false).Height(26).Clicked() {
								c.deps.OpenWithSystem(skipFile)
							}
						}
					})
					if st.LastError != "" {
						ui.Text(ctx, "错误："+st.LastError).FontSize(11.5).TextColor(pal.crimson)
					}
				})

			// Card 2: 00_AI输出还原区
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.RotateCcw()).Size(15, 15).TextColor(pal.emerald)
						ui.Text(ctx, "00_AI输出还原区（丢入即吐出正式还原版）").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if obsidianToggle(ctx.Key("mirror-restore-sw"), cfg.Mirror.AutoRestoreInbox, false).Clicked() {
							next := cfg
							next.Mirror.AutoRestoreInbox = !next.Mirror.AutoRestoreInbox
							_ = c.deps.Service.UpdateSafeDeskConfig(next)
						}
					})
					ui.Text(ctx, "把豆包 / DeepSeek / ChatGPT / Cursor 修改后的脱敏 Word / Excel / PPT / Markdown 直接放入「00_AI输出还原区」，系统会自动把代号无损还原并输出到「_已还原」子目录，绝不覆盖原始底稿。").
						FontSize(12).TextColor(pal.inkMuted)

					ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						if st.RestoreZoneDir != "" && c.deps.OpenWithSystem != nil {
							if obsidianButton(ctx.Key("mirror-open-inbox"), "打开 00_AI输出还原区", false).Height(28).Clicked() {
								_ = os.MkdirAll(st.RestoreZoneDir, 0o755)
								c.deps.OpenWithSystem(st.RestoreZoneDir)
							}
							if obsidianButton(ctx.Key("mirror-open-restored"), "打开 _已还原 目录", false).Height(28).Clicked() {
								out := filepath.Join(st.RestoreZoneDir, wd.RestoredOutputSubdir)
								_ = os.MkdirAll(out, 0o755)
								c.deps.OpenWithSystem(out)
							}
						}
						if obsidianButton(ctx.Key("mirror-scan-inbox"), "立即扫描还原", false).Height(28).Clicked() {
							go func() {
								reps, err := c.deps.Service.ProcessRestoreInboxOnce()
								if err != nil {
									c.showToast("还原失败: " + err.Error())
								} else if len(reps) == 0 {
									c.showToast("还原区暂无待处理文件")
								} else {
									c.showToast(fmt.Sprintf("已自动还原 %d 份正式交付版", len(reps)))
								}
							}()
						}
						if obsidianButton(ctx.Key("mirror-manual-restore"), "手选文件一键还原…", true).Height(28).Clicked() {
							c.pickAndRestoreSingleFile()
						}
					})
				})
		})
	})
}

func (c *controller) renderSettingsComplianceTab(ctx *ui.Context) {
	if c.deps.Service == nil {
		return
	}
	sum := c.deps.Service.ComplianceSummary()
	logs := c.deps.Service.ComplianceLogs(200)

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			ui.Row(ctx).Gap(10).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				ui.Column(ctx).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Text(ctx, "本地合规自证日志").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
					ui.Text(ctx, "全量记录脱敏、还原、打码与 Fail-Closed 拦截轨迹，仅存统计与回扫状态，绝不保存任何敏感明文").FontSize(12).TextColor(pal.inkMuted)
				})
				if obsidianButton(ctx.Key("cmp-exp-csv"), "导出 CSV 报表", false).Height(28).Clicked() {
					c.exportComplianceReport("csv")
				}
				if obsidianButton(ctx.Key("cmp-exp-json"), "导出 JSON 报表", true).Height(28).Clicked() {
					c.exportComplianceReport("json")
				}
			})

			// 4 Equal-Height KPI Cards
			ui.Row(ctx).Gap(12).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				kpi := func(key, title, val, sub string, col ui.Color) {
					ui.Column(ctx.Key(key)).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(14, 16).Gap(4).Radius(10).
						Background(pal.canvas).Border(1, pal.border).Children(func() {
						ui.Text(ctx, title).FontSize(11.5).TextColor(pal.inkMuted).SingleLine()
						ui.Text(ctx, val).Font(mygoui.MonoFont).FontSize(22).FontWeight(700).TextColor(col).SingleLine()
						ui.Text(ctx, sub).FontSize(11).TextColor(pal.inkMuted).SingleLine()
					})
				}
				kpi("cmp-kpi-1", "合规事件总数", fmt.Sprintf("%d", sum.TotalEvents), "全入口统一记录", pal.inkPrimary)
				kpi("cmp-kpi-2", "回扫通过放行", fmt.Sprintf("%d", sum.PassedEvents), "二次自检零残留", pal.emerald)
				kpi("cmp-kpi-3", "Fail-Closed 拦截", fmt.Sprintf("%d", sum.BlockedEvents), "异常/风险已熔断", pal.crimson)
				kpi("cmp-kpi-4", "累计保护实体", fmt.Sprintf("%d", sum.TotalRedactedHits), fmt.Sprintf("洗白元数据 %d 项", sum.TotalScrubbedMeta), pal.accent)
			})

			// Log Table Card
			ui.Column(ctx).Padding(16, 18).Gap(8).Radius(10).Background(pal.canvas).Border(1, pal.border).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, fmt.Sprintf("最近记录（%d 条）", len(logs))).FontSize(13.5).FontWeight(600).TextColor(pal.inkPrimary)
				if len(logs) == 0 {
					ui.Row(ctx).Padding(20, 12).Radius(7).Background(pal.listBg).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Text(ctx, "暂无合规记录；使用右键脱敏复制、全局安全粘贴、打码截图或安全镜像后将自动留痕。").FontSize(12).TextColor(pal.inkMuted)
					})
				} else {
					for i, item := range logs {
						if i >= 80 {
							break
						}
						stBg, stFg, stTxt := pal.emeraldBg, pal.emerald, "回扫通过"
						if item.AuditStatus == "blocked" {
							stBg, stFg, stTxt = pal.crimsonBg, pal.crimson, "安全拦截"
						} else if item.AuditStatus == "skipped" {
							stBg, stFg, stTxt = pal.amberBg, pal.amber, "安全跳过"
						}
						ui.Row(ctx.Key("cmp-row-"+item.ID)).
							Padding(8, 10).Gap(10).Radius(6).Background(pal.listBg).Border(1, pal.border).
							AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, time.Unix(item.Timestamp, 0).Format("01-02 15:04:05")).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).Width(94).Shrink(0)
							ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.accentBg).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, wd.ComplianceChannelLabel(item.Channel)).FontSize(10.5).FontWeight(600).TextColor(pal.accentText).SingleLine()
							})
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(ctx, item.TargetName).FontSize(12).FontWeight(500).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
								if item.Reason != "" {
									ui.Text(ctx, item.Reason).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
								}
							})
							if item.HitTotal > 0 {
								ui.Text(ctx, fmt.Sprintf("%d 处", item.HitTotal)).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.accentText).Shrink(0)
							}
							ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(stBg).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, stTxt).FontSize(10.5).FontWeight(600).TextColor(stFg).SingleLine()
							})
						})
					}
				}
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
				Title:     "选择安全镜像目录（独立于源工作区）",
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
		c.sdMirrorRootDraft = chosen
		c.invalidate()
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
		c.sdDraftsLoaded = false
		c.showToast(fmt.Sprintf("已导入 %d 条公司词条（规则=%t · OCR=%t）", res.ImportedEntries, res.AppliedRules, res.AppliedOCR))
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
			dst, _ = c.deps.SaveFile("导出本地合规自证报表", defaultName)
		} else {
			dst, _ = mygo.Dialog.Save(mygo.SaveDialogOptions{
				Parent:      win,
				Title:       "导出本地合规自证报表",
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
		c.showToast("已导出合规自证报表：" + filepath.Base(dst))
	}()
}
