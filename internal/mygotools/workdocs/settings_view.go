package workdocsui

import (
	"fmt"
	"runtime"
	"strconv"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	settingsTabConnect = "connect"
	settingsTabPolicy  = "policy"
	settingsTabDict    = "dict"
	settingsTabRulesAI = "rules_ai"
	settingsTabStats   = "stats"
	settingsTabAudit   = "audit"
	settingsTabGeneral = "general"
)

func settingsTabTitle(tab string) string {
	switch tab {
	case settingsTabSafeDesk:
		return "脱敏入口与截图"
	case settingsTabMirror:
		return "脱敏副本与还原"
	case settingsTabCompliance:
		return "脱敏安全记录"
	case settingsTabPolicy:
		return "网络与安全"
	case settingsTabDict:
		return "脱敏词典"
	case settingsTabRulesAI:
		return "识别与本地 AI"
	case settingsTabStats:
		return "统计概览"
	case settingsTabAudit:
		return "审计与快照"
	case settingsTabGeneral:
		return "通用与集成"
	default:
		return "Agent 接入"
	}
}

func (c *controller) prepareSettingsTab(tab string) {
	if c.deps.Service == nil {
		return
	}
	if tab == "" {
		tab = settingsTabConnect
	}
	switch tab {
	case settingsTabConnect:
		c.ensureMCPAgentsLoaded()
	case settingsTabPolicy:
		cfg := c.deps.Service.MCPConfig()
		c.mcpPortDraft.Set(strconv.Itoa(cfg.Port))
		c.mcpSnapDraft.Set(strconv.Itoa(cfg.SnapshotKeep))
	case settingsTabSafeDesk, settingsTabMirror:
		if !c.sdDraftsLoaded {
			c.loadSafeDeskDrafts()
		}
	}
}

func (c *controller) openSettings(tab string) {
	if tab != "" {
		c.settingsTab.Set(tab)
	} else if c.settingsTab.Peek() == "" {
		c.settingsTab.Set(settingsTabConnect)
	}
	c.closeAllTopMenus()
	c.wsMenuOpen.Set(false)
	c.prepareSettingsTab(c.settingsTab.Peek())
	c.page.Set(pageSettings)
}

type settingsSummaryState struct {
	mcpStatus     wd.MCPStatus
	mcpCfg        wd.MCPConfig
	stats         wd.ServiceStats
	deniedDirs    int
	localAIActive bool
	mirrorRunning bool
	auditCount    int
	cmpEvents     int
}

func (c *controller) renderSettingsPage() {
	if c.deps.Service == nil {
		return
	}

	// Reactive memos reading svcRev & auditRev — ZERO per-frame SQLite or UDP socket calls!
	summaryMemo := ui.NewMemoFunc(func() settingsSummaryState {
		_ = c.svcRev.Get()
		_ = c.auditRev.Get()
		st := c.deps.Service.MCPStatus()
		cfg := c.deps.Service.MCPConfig()
		stats := c.deps.Service.Stats("")
		policies := c.deps.Service.DirPolicies()
		lmStatus := c.deps.Service.LocalModelStatus()
		lmCfg := c.deps.Service.LocalModelConfig()
		mirrorSt := c.deps.Service.SafeMirrorStatus()
		cmpSum := c.deps.Service.ComplianceSummary()
		audits := c.deps.Service.Audits(160)

		deniedDirs := 0
		for _, p := range policies {
			if p.Access == wd.AccessDeny {
				deniedDirs++
			}
		}
		return settingsSummaryState{
			mcpStatus:     st,
			mcpCfg:        cfg,
			stats:         stats,
			deniedDirs:    deniedDirs,
			localAIActive: lmStatus.Ready && lmCfg.Enabled,
			mirrorRunning: mirrorSt.Running,
			auditCount:    len(audits),
			cmpEvents:     cmpSum.TotalEvents,
		}
	}, nil)

	ui.Row().Style(
		s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0),
		s.Align(s.Stretch), s.Background(pal.listBg),
	).Children(func() {
		c.renderSettingsSidebar(summaryMemo)

		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinWidth(0), s.MinHeight(0)).Children(func() {
			ui.DynamicOn(c.settingsTab.Get, func(tab string) {
				switch tab {
				case settingsTabSafeDesk:
					c.renderSettingsSafeDeskTab()
				case settingsTabMirror:
					c.renderSettingsMirrorTab()
				case settingsTabCompliance:
					c.renderSettingsComplianceTab()
				case settingsTabPolicy:
					c.renderMCPPolicyTab(summaryMemo)
				case settingsTabDict:
					c.renderSettingsDictTab()
				case settingsTabRulesAI:
					c.renderSettingsRulesAITab()
				case settingsTabStats:
					c.renderMCPStatsTab(summaryMemo)
				case settingsTabAudit:
					c.renderMCPAuditTab()
				case settingsTabGeneral:
					c.renderSettingsGeneralTab()
				default:
					c.renderMCPConnectTab(summaryMemo)
				}
			})
		})
	})
}

func (c *controller) renderSettingsSidebar(summaryMemo *ui.Memo[settingsSummaryState]) {
	ui.Column().Style(
		s.Width(232), s.Height(s.Fill), s.NoShrink(true),
		s.Padding(14, 12, 12, 12), s.Gap(12),
		s.Background(pal.rail), s.BorderWidth(0, 1, 0, 0), s.BorderColor(pal.border),
	).Children(func() {
		// Back to document workspace button
		ui.Row().Style(
			s.Height(34), s.Padding(0, 10), s.Gap(7), s.Radius(7),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.borderStrong),
			s.Align(s.Center), s.AlignSelf(s.Stretch), s.Cursor(s.CursorPointer), s.NoShrink(true),
			s.Hover(s.Background(pal.selected), s.BorderColor(pal.accentBorder)),
		).OnClick(func() {
			c.page.Set(pageWorkspace)
		}).Children(func() {
			ui.Icon(lucide.ArrowLeft()).Style(s.Width(14), s.Height(14), s.TextColor(pal.accent))
			ui.Text("返回文档台").Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
			mygoui.KbdChip("Esc", false)
		})

		// Compact live MCP service status card
		ui.Column().Style(
			s.Padding(11, 12), s.Gap(7), s.Radius(9),
			s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
			s.AlignSelf(s.Stretch), s.NoShrink(true),
		).Children(func() {
			ui.Row().Style(s.Gap(7), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Show(c.mcpRunningSig, func() {
					mygoui.PulseDot(pal.statusDot, c.mcpRunningSig)
				}, func() {
					ui.Box().Style(s.Width(8), s.Height(8), s.Radius(4), s.Background(pal.inkMuted), s.NoShrink(true))
				})
				ui.Text("MCP 服务").Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
				wdToggle(func() bool { return summaryMemo.Get().mcpCfg.Enabled }, nil, func() {
					next := summaryMemo.Peek().mcpCfg
					next.Enabled = !next.Enabled
					_ = c.deps.Service.UpdateMCPConfig(next)
					if next.Enabled {
						c.showToast("已启动 MCP 服务")
					} else {
						c.showToast("已停止 MCP 服务")
					}
				})
			})
			ui.Row().Style(s.Gap(6), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text(func() string {
					if summaryMemo.Get().mcpStatus.Running {
						return "运行中"
					}
					return "已停止"
				}).Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary), s.NoWrap(true))
				ui.Show(func() bool {
					sm := summaryMemo.Get()
					return sm.mcpCfg.AllowLAN && sm.mcpStatus.Running
				}, func() {
					ui.Row().Style(
						s.Height(17), s.Padding(0, 5), s.Radius(3),
						s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder), s.Align(s.Center),
					).Children(func() {
						ui.Text("LAN").Style(s.FontSize(9), s.FontWeight(s.Bold), s.TextColor(pal.accentText), s.NoWrap(true))
					})
				})
				ui.Box().Style(s.Grow(1))
				ui.Text(func() string {
					return fmt.Sprintf(":%d", summaryMemo.Get().mcpStatus.Port)
				}).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
			})
			ui.Show(func() bool { return summaryMemo.Get().mcpStatus.LastError != "" }, func() {
				ui.Text(func() string { return summaryMemo.Get().mcpStatus.LastError }).Style(
					s.FontSize(10), s.TextColor(pal.crimson), s.NoWrap(true), s.Ellipsis("…"),
				)
			})
		})

		// Grouped Settings Navigation
		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(s.Gap(12), s.AlignSelf(s.Stretch)).Children(func() {
				navItem := func(id, label string, icon *ui.SVG, badge func() (string, bool)) {
					isActive := func() bool {
						cur := c.settingsTab.Get()
						if cur == "" {
							cur = settingsTabConnect
						}
						return cur == id
					}
					ui.Row().Style(
						s.Height(34), s.Padding(0, 10), s.Gap(9), s.Radius(7),
						s.Align(s.Center), s.Cursor(s.CursorPointer), s.AlignSelf(s.Stretch),
						s.Dynamic(func() s.Attr {
							if isActive() {
								return s.Of(s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder))
							}
							return s.Hover(s.Background(pal.hover))
						}),
					).OnClick(func() {
						c.prepareSettingsTab(id)
						c.settingsTab.Set(id)
					}).Children(func() {
						ui.Icon(icon).Style(
							s.Width(15), s.Height(15), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.TextColor(pal.accent)
								}
								return s.TextColor(pal.inkSecondary)
							}),
						)
						ui.Text(label).Style(
							s.FontSize(13), s.Grow(1), s.MinWidth(0), s.NoWrap(true),
							s.Dynamic(func() s.Attr {
								if isActive() {
									return s.Of(s.FontWeight(s.Semibold), s.TextColor(pal.accentText))
								}
								return s.Of(s.FontWeight(s.Medium), s.TextColor(pal.inkSecondary))
							}),
						)
						if badge != nil {
							hasBadge := ui.NewMemo(func() bool {
								txt, _ := badge()
								return txt != ""
							})
							ui.Show(hasBadge, func() {
								ui.Row().Style(
									s.Height(18), s.Padding(0, 6), s.Radius(9),
									s.Align(s.Center), s.NoShrink(true),
									s.Dynamic(func() s.Attr {
										_, acc := badge()
										if acc {
											return s.Background(pal.emeraldBg)
										}
										if isActive() {
											return s.Background(pal.canvas)
										}
										return s.Background(pal.subtle)
									}),
								).Children(func() {
									ui.Text(func() string {
										txt, _ := badge()
										return txt
									}).Style(
										s.Font(mygoui.MonoFont), s.FontSize(10), s.FontWeight(s.Semibold), s.NoWrap(true),
										s.Dynamic(func() s.Attr {
											_, acc := badge()
											if acc {
												return s.TextColor(pal.emerald)
											}
											if isActive() {
												return s.TextColor(pal.accentText)
											}
											return s.TextColor(pal.inkMuted)
										}),
									)
								})
							})
						}
					})
				}

				navGroup := func(title string, items func()) {
					ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Text(title).Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.inkMuted), s.Padding(0, 10, 3, 10))
						items()
					})
				}

				navGroup("安全工作台", func() {
					navItem(settingsTabSafeDesk, "脱敏入口与截图", lucide.ShieldCheck(), nil)
					navItem(settingsTabMirror, "脱敏副本与还原", lucide.FolderSync(), func() (string, bool) {
						if summaryMemo.Get().mirrorRunning {
							return "ON", true
						}
						return "", false
					})
				})

				navGroup("隐私与脱敏", func() {
					navItem(settingsTabDict, "脱敏词典", lucide.Shield(), func() (string, bool) {
						if n := summaryMemo.Get().stats.DictionaryCount; n > 0 {
							return fmt.Sprintf("%d", n), false
						}
						return "", false
					})
					navItem(settingsTabRulesAI, "识别与本地 AI", lucide.Sparkles(), func() (string, bool) {
						if summaryMemo.Get().localAIActive {
							return "AI", true
						}
						return "", false
					})
				})

				navGroup("AI 与 MCP", func() {
					navItem(settingsTabConnect, "Agent 接入", lucide.Plug(), nil)
					navItem(settingsTabPolicy, "网络与安全", lucide.SlidersHorizontal(), func() (string, bool) {
						if n := summaryMemo.Get().deniedDirs; n > 0 {
							return fmt.Sprintf("%d", n), false
						}
						return "", false
					})
				})

				navGroup("洞察与审计", func() {
					navItem(settingsTabStats, "统计概览", lucide.BarChart3(), nil)
					navItem(settingsTabCompliance, "脱敏安全记录", lucide.FileCheck2(), func() (string, bool) {
						if n := summaryMemo.Get().cmpEvents; n > 0 {
							return fmt.Sprintf("%d", n), false
						}
						return "", false
					})
					navItem(settingsTabAudit, "审计与快照", lucide.ScrollText(), func() (string, bool) {
						if n := summaryMemo.Get().auditCount; n > 0 {
							return fmt.Sprintf("%d", n), false
						}
						return "", false
					})
				})

				navGroup("常规", func() {
					navItem(settingsTabGeneral, "通用与集成", lucide.Settings(), nil)
				})
			})
		})

		// Clean bottom inventory footer
		ui.Row().Style(
			s.Padding(10, 8, 0, 8), s.Gap(6), s.Align(s.Center),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch), s.NoShrink(true),
		).Children(func() {
			ui.Icon(lucide.Database()).Style(s.Width(12), s.Height(12), s.TextColor(pal.inkMuted))
			ui.Text(func() string {
				st := summaryMemo.Get().stats
				return fmt.Sprintf("索引 %s 份 · 词典 %d 条", formatCompactInt(st.TotalDocs), st.DictionaryCount)
			}).Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
		})
	})
}

func (c *controller) renderSettingsGeneralTab() {
	workspacesMemo := ui.NewMemoFunc(func() []wd.Workspace {
		_ = c.svcRev.Get()
		return c.deps.Service.Workspaces()
	}, nil)

	if runtime.GOOS == "windows" {
		c.ensureShareTargetStatusAsync()
	}

	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0), s.Background(pal.listBg)).Children(func() {
		ui.Column().Style(s.Padding(22, 28, 28, 28), s.Gap(18), s.AlignSelf(s.Stretch)).Children(func() {
			ui.Column().Style(s.Gap(3), s.AlignSelf(s.Stretch)).Children(func() {
				ui.Text("通用与集成").Style(s.FontSize(19), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary))
				ui.Text("集中管理已挂载工作区、系统级转发集成与常用键盘快捷键").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
			})

			// Card 1: Mounted Workspaces Management
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(10), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.FolderCog()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text(func() string {
						return fmt.Sprintf("已挂载工作区 (%d)", len(workspacesMemo.Get()))
					}).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					wdButton("+ 挂载工作文件夹", true, func() {
						c.pickAndMountWorkspace()
					}, s.Height(28))
				})

				hasWS := ui.NewMemo(func() bool { return len(workspacesMemo.Get()) > 0 })
				ui.Show(hasWS, func() {
					ui.For(workspacesMemo, func(ws wd.Workspace) string { return ws.ID }, func(ws wd.Workspace) {
						isActive := func() bool { return c.activeWorkspaceID.Get() == ws.ID }
						isConfirm := func() bool { return c.unmountConfirmID.Get() == ws.ID }

						ui.Row().Style(
							s.Padding(10, 12), s.Gap(10), s.Radius(8),
							s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.AlignSelf(s.Stretch),
						).Children(func() {
							ui.Box().Style(
								s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true),
								s.Dynamic(func() s.Attr {
									if isActive() {
										return s.Background(pal.accent)
									}
									return s.Background(pal.borderStrong)
								}),
							)
							ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
								ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
									ui.Text(ws.Name).Style(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
									if ws.IsOneDrive {
										ui.Row().Style(
											s.Height(18), s.Padding(0, 6), s.Radius(4),
											s.Background(pal.cobaltBg), s.BorderWidth(1), s.BorderColor(pal.cobaltBorder),
											s.Align(s.Center), s.NoShrink(true),
										).Children(func() {
											ui.Text("OneDrive").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.cobaltText), s.NoWrap(true))
										})
									}
									ui.Show(isActive, func() {
										ui.Row().Style(
											s.Height(18), s.Padding(0, 6), s.Radius(4),
											s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
											s.Align(s.Center), s.NoShrink(true),
										).Children(func() {
											ui.Text("当前").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
										})
									})
								})
								ui.Text(ws.RootPath).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
							})

							ui.Row().Style(
								s.Height(22), s.Padding(0, 8), s.Radius(4),
								s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
								s.Align(s.Center), s.NoShrink(true),
							).Children(func() {
								ui.Text(fmt.Sprintf("%d 份文档", ws.DocCount)).Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.TextColor(pal.inkSecondary), s.NoWrap(true))
							})

							wdButton("刷新索引", false, func() {
								go func(wsID, name string) {
									_ = c.deps.Service.IndexWorkspace(wsID)
									c.showToast("已刷新工作区「" + name + "」")
								}(ws.ID, ws.Name)
							}, s.Height(26))

							ui.Show(func() bool { return !isActive() }, func() {
								wdButton("切换", false, func() {
									c.switchWorkspaceTabs(c.activeWorkspaceID.Peek(), ws.ID)
									c.activeWorkspaceID.Set(ws.ID)
									c.page.Set(pageWorkspace)
									c.persistUIState()
								}, s.Height(26))
							})

							ui.Show(isConfirm, func() {
								ui.Row().Style(
									s.Height(26), s.Padding(0, 9), s.Radius(5),
									s.Background(pal.crimson), s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
								).OnClick(func() {
									c.unmountConfirmID.Set("")
									_ = c.deps.Service.RemoveWorkspace(ws.ID)
									if c.activeWorkspaceID.Peek() == ws.ID {
										c.switchWorkspaceTabs(ws.ID, "")
										c.activeWorkspaceID.Set("")
										c.persistUIState()
									}
									c.showToast("已解绑工作区（本地文件完好保留）")
								}).Children(func() {
									ui.Text("确认解绑").Style(s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.white), s.NoWrap(true))
								})
							}, func() {
								ui.Row().Style(
									s.Height(26), s.Padding(0, 9), s.Radius(5),
									s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
									s.Align(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
									s.Hover(s.Background(pal.crimsonBg), s.BorderColor(pal.crimsonBorder)),
								).OnClick(func() {
									c.unmountConfirmID.Set(ws.ID)
								}).Children(func() {
									ui.Text("解绑").Style(s.FontSize(11), s.FontWeight(s.Medium), s.TextColor(pal.crimson), s.NoWrap(true))
								})
							})
						})
					})
				}, func() {
					ui.Row().Style(
						s.Padding(14, 14), s.Radius(7),
						s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
						s.Align(s.Center), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Text("尚未挂载任何工作文档文件夹，点击右上角「+ 挂载工作文件夹」即可原位接入。").Style(s.FontSize(12), s.TextColor(pal.inkMuted))
					})
				})
			})

			// Card 2: System Integration (Windows WeChat Share Target)
			if runtime.GOOS == "windows" {
				ui.Column().Style(
					s.Padding(18, 20), s.Gap(12), s.Radius(10),
					s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
					s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
					s.AlignSelf(s.Stretch),
				).Children(func() {
					ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
						ui.Icon(lucide.Share2()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
						ui.Text("系统集成").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
					})
					ui.Row().Style(
						s.Padding(10, 0, 0, 0), s.Gap(12), s.Align(s.Center),
						s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.AlignSelf(s.Stretch),
					).Children(func() {
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
							ui.Row().Style(s.Gap(7), s.Align(s.Center)).Children(func() {
								ui.Text("微信「转发到其他应用」归档目标").Style(s.FontSize(13), s.FontWeight(s.Medium), s.TextColor(pal.inkPrimary), s.NoWrap(true))
								ui.Show(func() bool { return c.shareTargetStatus.Get().Registered }, func() {
									ui.Row().Style(s.Height(18), s.Padding(0, 6), s.Radius(4), s.Background(pal.emeraldBg), s.Align(s.Center), s.NoShrink(true)).Children(func() {
										ui.Text("已就绪").Style(s.FontSize(10), s.FontWeight(s.Semibold), s.TextColor(pal.emerald), s.NoWrap(true))
									})
								})
							})
							ui.Text("注册后可在微信消息/文件右键「转发 → 其他应用 → 方寸工作文档」，一键选择工作区目录归档。").Style(s.FontSize(11), s.TextColor(pal.inkMuted))
						})
						wdButtonDyn(func() string {
							if c.shareTargetStatus.Get().Registered {
								return "重新注册"
							}
							return "立即注册"
						}, func() bool { return !c.shareTargetStatus.Get().Registered }, nil, func() {
							go func() {
								next, err := c.deps.Service.RegisterShareTarget()
								c.post(func() {
									c.shareTargetStatus.Set(next)
									c.shareStatusQueried.Store(true)
									if err != nil {
										c.showToast(err.Error())
									} else {
										c.showToast("已注册微信「转发 → 其他应用 → 方寸工作文档」")
									}
								})
							}()
						}, s.Height(28))
					})
				})
			}

			// Card 3: Keyboard Shortcuts Reference
			ui.Column().Style(
				s.Padding(18, 20), s.Gap(12), s.Radius(10),
				s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
				s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(28, 25, 23, 0.04)}),
				s.AlignSelf(s.Stretch),
			).Children(func() {
				ui.Row().Style(s.Height(28), s.Gap(8), s.Align(s.Center), s.AlignSelf(s.Stretch)).Children(func() {
					ui.Icon(lucide.Keyboard()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accent))
					ui.Text("常用快捷键").Style(s.FontSize(14), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.Grow(1), s.NoWrap(true))
				})

				mod := "Ctrl"
				if runtime.GOOS == "darwin" {
					mod = "⌘"
				}
				shortcuts := []struct {
					keys string
					desc string
				}{
					{mod + " + ,", "打开 / 关闭设置中心"},
					{mod + " + K", "打开快速命令面板"},
					{mod + " + F", "聚焦全局文档搜索"},
					{mod + " + Shift + M", "切换原文 / 脱敏视角"},
					{mod + " + Shift + D", "快速新增敏感词"},
					{mod + " + Shift + C", "复制当前文档脱敏文本"},
					{mod + " + M", "移动所选文档到目标目录"},
					{mod + " + W", "关闭当前文档标签页"},
					{"Esc", "返回文档台 / 关闭当前弹框"},
				}
				for i := 0; i < len(shortcuts); i += 2 {
					ui.Row().Style(s.Gap(10), s.Align(s.Stretch), s.AlignSelf(s.Stretch)).Children(func() {
						for j := i; j < i+2; j++ {
							if j >= len(shortcuts) {
								ui.Box().Style(s.Grow(1), s.MinWidth(0))
								continue
							}
							sc := shortcuts[j]
							ui.Row().Style(
								s.Grow(1), s.MinWidth(0), s.Padding(8, 12), s.Gap(10), s.Radius(7),
								s.Background(pal.listBg), s.BorderWidth(1), s.BorderColor(pal.border),
								s.Align(s.Center), s.AlignSelf(s.Stretch),
							).Children(func() {
								ui.Text(sc.desc).Style(s.FontSize(12), s.TextColor(pal.inkPrimary), s.Grow(1), s.MinWidth(0), s.NoWrap(true), s.Ellipsis("…"))
								mygoui.KbdChip(sc.keys, false)
							})
						}
					})
				}
			})
		})
	})
}
