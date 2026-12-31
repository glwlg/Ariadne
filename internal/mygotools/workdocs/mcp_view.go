package workdocsui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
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

// -----------------------------------------------------------------------------
// Settings Tab: Agent 接入 (Mainstream Agents + Conditional Astrorder + Endpoints + Manual Config + Tools)
// -----------------------------------------------------------------------------

func (c *controller) ensureMCPAgentsLoaded() {
	if c.mcpAgentsLoaded || c.deps.Service == nil {
		return
	}
	c.mcpAgents = c.deps.Service.ListAgentIntegrations()
	c.mcpAstrorderInstalled = c.deps.Service.DetectAstrorderInstalled()
	c.mcpAgentsLoaded = true
}

func (c *controller) refreshMCPAgents() {
	if c.deps.Service == nil {
		return
	}
	c.mcpAgents = c.deps.Service.ListAgentIntegrations()
	c.mcpAstrorderInstalled = c.deps.Service.DetectAstrorderInstalled()
	c.mcpAgentsLoaded = true
}

func (c *controller) renderMCPConnectTab(ctx *ui.Context, st wd.MCPStatus, cfg wd.MCPConfig) {
	c.ensureMCPAgentsLoaded()
	pluginDir := c.deps.Service.AstrorderPluginDir()
	effURL := c.deps.Service.AstrorderPluginEffectiveURL()
	if c.mcpConfigTab == "" {
		if cfg.AllowLAN {
			c.mcpConfigTab = "lan"
		} else {
			c.mcpConfigTab = "http"
		}
	}
	if c.mcpAgentRegion == "" {
		c.mcpAgentRegion = "all"
	}

	detectedCount := 0
	installedCount := 0
	for _, ag := range c.mcpAgents {
		if ag.Detected {
			detectedCount++
		}
		if ag.MCPInstalled && ag.SkillInstalled {
			installedCount++
		}
	}

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			// Page header
			ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "Agent 接入").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
				subTitle := "一键向常用 AI Agent 自动写入 MCP 与使用规范 Skill，或手动复制 HTTP / Stdio 配置"
				if c.mcpAstrorderInstalled {
					subTitle = "支持常用 AI Agent 一键自动接入 MCP + Skill、星序插件接入，以及手动配置 HTTP / Stdio 客户端"
				}
				ui.Text(ctx, subTitle).FontSize(12).TextColor(pal.inkMuted)
			})

			// Card 1: Mainstream Global & Domestic AI Agents One-Click MCP + Skill Auto-Installer
			ui.Column(ctx).
				Padding(18, 20).Gap(14).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 2, 8, 0, ui.RGBA(28, 25, 23, 0.05)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Gap(10).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
						ui.Row(ctx).Size(30, 30).Radius(8).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
							ui.Icon(ctx, lucide.Cpu()).Size(15, 15).TextColor(pal.accent)
						})
						ui.Column(ctx).Grow(1).MinWidth(200).Gap(2).Children(func() {
							ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Text(ctx, "Agent 自动接入").FontSize(15).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
								ui.Row(ctx).Height(20).Padding(0, 8).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, "MCP + Skill 一键安装").FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
								})
								if detectedCount > 0 {
									ui.Row(ctx).Height(20).Padding(0, 8).Radius(4).Background(pal.emeraldBg).AlignItems(ui.Center).Children(func() {
										ui.Text(ctx, fmt.Sprintf("检测到 %d 个 · 已接入 %d 个", detectedCount, installedCount)).FontSize(10).FontWeight(600).TextColor(pal.statusDot).SingleLine()
									})
								}
							})
							ui.Text(ctx, "自动增量写入 MCP 端点与 SKILL.md（自动保留原有配置与 .fancun.bak 备份），支持一键更新或移除").
								FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
						})
						if detectedCount > 0 {
							if obsidianButton(ctx.Key("ag-install-all"), fmt.Sprintf("一键接入已检测 (%d)", detectedCount), true).Height(28).Clicked() {
								n, failed := c.deps.Service.InstallAllDetectedAgents()
								c.refreshMCPAgents()
								if len(failed) > 0 {
									c.showToast(fmt.Sprintf("已接入 %d 个 Agent，%d 个失败：%s", n, len(failed), failed[0]))
								} else {
									c.showToast(fmt.Sprintf("已为 %d 个已检测 Agent 自动安装 MCP 与 Skill", n))
								}
								c.invalidate()
							}
						}
						if obsidianButton(ctx.Key("ag-refresh"), "刷新检测", false).Height(28).Clicked() {
							c.refreshMCPAgents()
							c.showToast("已重新扫描本机已安装的 AI Agent")
							c.invalidate()
						}
					})

					// Region filter tabs (全部 / 国际 / 国内)
					ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						regionTabs := []struct {
							id    string
							label string
						}{
							{"all", "全部"},
							{"global", "国际"},
							{"domestic", "国内"},
						}
						for _, rt := range regionTabs {
							active := c.mcpAgentRegion == rt.id
							bg := pal.subtle
							fg := pal.inkSecondary
							fw := 500
							if active {
								bg = pal.accentBg
								fg = pal.accentText
								fw = 600
							}
							pill := ui.Row(ctx.Key("ag-reg-"+rt.id)).Height(24).Padding(0, 10).Radius(5).Background(bg).AlignItems(ui.Center).Cursor(ui.CursorPointer)
							if active {
								pill.Border(1, pal.accentBorder)
							}
							pill.Children(func() {
								ui.Text(ctx, rt.label).FontSize(11).FontWeight(fw).TextColor(fg).SingleLine()
							})
							if pill.Clicked() {
								c.mcpAgentRegion = rt.id
								c.invalidate()
							}
						}
					})

					// Filtered 2-column grid of Agent cards
					var filtered []wd.AgentIntegrationStatus
					for _, ag := range c.mcpAgents {
						if c.mcpAgentRegion == "all" || ag.Region == c.mcpAgentRegion {
							filtered = append(filtered, ag)
						}
					}
					for i := 0; i < len(filtered); i += 2 {
						ui.Row(ctx).Gap(10).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
							c.renderAgentIntegrationCard(ctx, filtered[i])
							if i+1 < len(filtered) {
								c.renderAgentIntegrationCard(ctx, filtered[i+1])
							} else {
								ui.Box(ctx).Grow(1).MinWidth(0)
							}
						})
					}
				})

			// Card 2: Conditional Astrorder External Plugin Card (ONLY shown when Astrorder is detected on host)
			if c.mcpAstrorderInstalled {
				ui.Column(ctx).
					Padding(18, 20).Gap(14).Radius(10).
					Background(pal.canvas).Border(1, pal.accentBorder).
					Shadow(0, 2, 8, 0, ui.RGBA(180, 105, 30, 0.08)).
					AlignSelf(ui.Stretch).
					Children(func() {
						ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
							ui.Row(ctx).Size(30, 30).Radius(8).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								ui.Icon(ctx, lucide.Sparkles()).Size(15, 15).TextColor(pal.accent)
							})
							ui.Column(ctx).Grow(1).MinWidth(180).Gap(2).Children(func() {
								ui.Row(ctx).Gap(8).AlignItems(ui.Center).Children(func() {
									ui.Text(ctx, "星序插件接入").FontSize(15).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
									ui.Row(ctx).Height(20).Padding(0, 8).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
										ui.Text(ctx, "MCP + Skill 自动同步").FontSize(10).FontWeight(600).TextColor(pal.accentText).SingleLine()
									})
								})
								ui.Text(ctx, fmt.Sprintf("默认端点 %s · 插件包不含明文 Token，凭证由星序保险库原生加密保存", effURL)).
									FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
							})
						})

						// 3 crisp numbered step cards side-by-side (stretched to equal height)
						ui.Row(ctx).Gap(10).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
							stepCard := func(num, title, desc string) {
								ui.Column(ctx).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(10, 12).Gap(5).Radius(8).Background(pal.listBg).Border(1, pal.border).Children(func() {
									ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
										ui.Row(ctx).Size(18, 18).Radius(9).Background(pal.accent).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
											ui.Text(ctx, num).Font(mygoui.MonoFont).FontSize(10).FontWeight(700).TextColor(pal.white).SingleLine()
										})
										ui.Text(ctx, title).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
									})
									ui.Text(ctx, desc).FontSize(11).LineHeight(1.45).TextColor(pal.inkSecondary)
								})
							}
							stepCard("1", "本地安装插件", "星序「设置 → 功能与插件 → 本地安装」粘贴下方目录路径或导入 ZIP。")
							stepCard("2", "粘贴 Token 并测连", "打开插件「配置」，确认端点并粘贴 Token，点「测试连接」与「保存配置」。")
							stepCard("3", "开启开关授权", "打开插件开关确认授权，自动向全部 Agent 同步脱敏 MCP 与文档规范 Skill。")
						})

						// Materialized directory path + action buttons
						ui.Row(ctx).Gap(8).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
							ui.Row(ctx).Height(28).Padding(0, 10).Radius(6).Background(pal.subtle).Border(1, pal.border).AlignItems(ui.Center).Grow(1).MinWidth(220).Children(func() {
								ui.Text(ctx, pluginDir).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkSecondary).SingleLine().Ellipsis("…")
							})
							if obsidianButton(ctx.Key("ao-copy-dir"), "复制插件目录路径", true).Height(28).Clicked() {
								dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized()
								if err != nil {
									c.showToast("刷新插件目录失败：" + err.Error())
								} else {
									c.copyText(dir, "已复制星序插件目录路径，请到星序「本地安装」粘贴")
								}
							}
							if obsidianButton(ctx.Key("ao-export-zip"), "导出插件 ZIP", false).Height(28).Clicked() {
								c.exportAstrorderPluginZIPDialog()
							}
							if obsidianButton(ctx.Key("ao-copy-token"), "复制 Token", false).Height(28).Clicked() {
								c.copyText(st.Token, "已复制访问 Token，请在星序插件配置中粘贴")
							}
							if c.deps.RevealInExplorer != nil {
								openBtn := ui.ButtonBase(ctx.Key("ao-open-dir")).
									Size(28, 28).Radius(5).Border(1, pal.border).Background(pal.canvas).
									AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
								if openBtn.Hovered() {
									openBtn.Background(pal.subtle)
								}
								openBtn.Children(func() {
									ui.Icon(ctx, lucide.FolderOpen()).Size(13, 13).TextColor(pal.inkSecondary)
								})
								if openBtn.Clicked() {
									if dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized(); err == nil {
										_ = c.deps.RevealInExplorer(dir)
									}
								}
							}
						})
					})
			}

			// Row 2: Endpoints & Credentials (left) + Manual Client JSON Config (right) — strictly equal height & aligned headers
			ui.Row(ctx).Gap(16).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
				// Card 2: Endpoints & Token
				ui.Column(ctx).
					Grow(11).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(12).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "连接端点与凭证").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
							if obsidianButton(ctx.Key("mcp-ping-btn"), "测试连接", false).Height(26).Clicked() {
								go func() {
									ms, err := c.deps.Service.PingMCPHealth()
									if err != nil {
										c.mcpPingOK = false
										c.mcpPingStatus = "异常：" + err.Error()
									} else {
										c.mcpPingOK = true
										c.mcpPingStatus = fmt.Sprintf("正常 · %dms", ms)
									}
									c.invalidate()
								}()
							}
						})
						if c.mcpPingStatus != "" {
							fg := pal.crimson
							if c.mcpPingOK {
								fg = pal.statusDot
							}
							ui.Text(ctx, c.mcpPingStatus).Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(fg)
						}

						c.renderCopyableMonoRow(ctx, "mcp-ep", "本机", st.Endpoint, "已复制本机 MCP HTTP 地址")

						if cfg.AllowLAN {
							lanVal := st.LANEndpoint
							if lanVal == "" {
								lanVal = fmt.Sprintf("未检测到局域网 IP（端口 %d）", st.Port)
							}
							c.renderCopyableMonoRow(ctx, "mcp-lan-ep", "局域网", lanVal, "已复制局域网 MCP HTTP 地址")
							if len(st.LANEndpoints) > 1 {
								ui.Row(ctx).Gap(5).Padding(0, 0, 0, 50).Wrap().AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
									ui.Text(ctx, "其他网卡:").FontSize(10).TextColor(pal.inkMuted).SingleLine()
									limit := min(len(st.LANEndpoints), 4)
									for i := 1; i < limit; i++ {
										ep := st.LANEndpoints[i]
										chip := ui.Row(ctx.Key(fmt.Sprintf("mcp-lan-alt-%d", i))).
											Height(20).Padding(0, 6).Radius(4).
											Background(pal.subtle).Border(1, pal.border).
											AlignItems(ui.Center).Cursor(ui.CursorPointer)
										if chip.Hovered() {
											chip.BorderColor(pal.accentBorder)
										}
										chip.Children(func() {
											ui.Text(ctx, strings.TrimPrefix(strings.TrimSuffix(ep, "/mcp"), "http://")).
												Font(mygoui.MonoFont).FontSize(10).TextColor(pal.inkSecondary).SingleLine()
										})
										if chip.Clicked() {
											c.copyText(ep, "已复制局域网地址："+ep)
										}
									}
								})
							}
						}

						// Token row
						displayTok := maskSecretToken(st.Token)
						if c.showTokenPlain {
							displayTok = st.Token
						}
						ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "Token").FontSize(11).FontWeight(500).TextColor(pal.inkMuted).Width(44).Shrink(0)
							ui.Row(ctx).Height(28).Padding(0, 8).Radius(5).Background(pal.subtle).Border(1, pal.border).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
								ui.Text(ctx, displayTok).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
							})
							eyeBtn := ui.ButtonBase(ctx.Key("mcp-tok-eye")).Size(28, 28).Radius(5).Border(1, pal.border).Background(pal.canvas).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
							if eyeBtn.Hovered() {
								eyeBtn.Background(pal.subtle)
							}
							eyeBtn.Children(func() {
								if c.showTokenPlain {
									ui.Icon(ctx, lucide.EyeOff()).Size(12, 12).TextColor(pal.inkSecondary)
								} else {
									ui.Icon(ctx, lucide.Eye()).Size(12, 12).TextColor(pal.inkSecondary)
								}
							})
							if eyeBtn.Clicked() {
								c.showTokenPlain = !c.showTokenPlain
								c.invalidate()
							}

							cpBtn := ui.ButtonBase(ctx.Key("mcp-tok-cp")).Size(28, 28).Radius(5).Border(1, pal.border).Background(pal.canvas).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
							if cpBtn.Hovered() {
								cpBtn.Background(pal.subtle)
							}
							cpBtn.Children(func() { ui.Icon(ctx, lucide.Copy()).Size(12, 12).TextColor(pal.inkSecondary) })
							if cpBtn.Clicked() {
								c.copyText(st.Token, "已复制 Bearer Token")
							}

							rotBtn := ui.ButtonBase(ctx.Key("mcp-tok-rot")).Size(28, 28).Radius(5).Border(1, pal.border).Background(pal.canvas).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
							if rotBtn.Hovered() {
								rotBtn.Background(pal.subtle)
							}
							rotBtn.Children(func() { ui.Icon(ctx, lucide.RefreshCw()).Size(12, 12).TextColor(pal.inkSecondary) })
							if rotBtn.Clicked() {
								next := cfg
								next.Token = ""
								_ = c.deps.Service.UpdateMCPConfig(next)
								c.mcpAgentsLoaded = false
								c.showToast("已重置本地 MCP Token（请在上方更新已接入 Agent 的配置）")
							}
						})

						c.renderCopyableMonoRow(ctx, "mcp-stdio", "Stdio", st.StdioCommand, "已复制 Stdio 启动命令")

						ui.Box(ctx).Grow(1)
						ui.Row(ctx).Height(26).Padding(0, 2).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.Lock()).Size(12, 12).TextColor(pal.inkMuted)
							ui.Text(ctx, "HTTP 端点强制校验 Authorization: Bearer Token，并实时执行脱敏与目录隔离").FontSize(11).TextColor(pal.inkMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
						})
					})

				// Card 3: Manual JSON Client Config
				ui.Column(ctx).
					Grow(10).MinWidth(0).AlignSelf(ui.Stretch).Padding(18, 20).Gap(12).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					Children(func() {
						ui.Row(ctx).Height(28).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "手动客户端配置").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
							for _, tab := range []struct {
								id, label string
							}{
								{"http", "本机 HTTP"},
								{"lan", "局域网"},
								{"stdio", "Stdio"},
							} {
								if tab.id == "lan" && !cfg.AllowLAN {
									continue
								}
								if chipPill(ctx.Key("mc-tab-"+tab.id), tab.label, c.mcpConfigTab == tab.id).Clicked() {
									c.mcpConfigTab = tab.id
									c.invalidate()
								}
							}
						})

						activeMode := c.mcpConfigTab
						if activeMode == "lan" && !cfg.AllowLAN {
							activeMode = "http"
						}
						cfgJSON := c.deps.Service.ClientConfigJSON(activeMode)
						displayJSON := cfgJSON
						if !c.showTokenPlain && st.Token != "" {
							displayJSON = strings.ReplaceAll(displayJSON, st.Token, maskSecretToken(st.Token))
						}
						ui.Column(ctx).Padding(10, 12).Radius(7).Background(pal.listBg).Border(1, pal.border).Grow(1).MinHeight(124).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, displayJSON).Font(mygoui.MonoFont).FontSize(11).LineHeight(1.45).TextColor(pal.inkSecondary)
						})
						ui.Row(ctx).Height(26).Gap(8).AlignItems(ui.Center).Justify(ui.End).AlignSelf(ui.Stretch).Children(func() {
							copyLbl := "复制配置 JSON"
							if activeMode == "lan" {
								copyLbl = "复制局域网配置"
							}
							if obsidianButton(ctx.Key("mcp-copy-active-json"), copyLbl, true).Height(26).Clicked() {
								c.copyText(cfgJSON, "已复制 MCP 客户端配置 JSON")
							}
						})
					})
			})

			// Card 4: Exposed MCP Tools (8) in clean 2-column grid
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.Terminal()).Size(14, 14).TextColor(pal.accent)
						ui.Text(ctx, "已暴露给 Agent 的 MCP 工具 (8)").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1)
						ui.Text(ctx, "全部读写工具自动执行脱敏、目录隔离与审计留痕").FontSize(11).TextColor(pal.inkMuted)
					})
					tools := []struct {
						name  string
						desc  string
						tag   string
						write bool
					}{
						{"docs_list_workspaces", "列出已挂载工作区与权限状态", "只读", false},
						{"docs_list_tree", "浏览脱敏目录树并过滤禁止目录", "脱敏", false},
						{"docs_search", "全文 / 拼音 / OCR 跨文档检索", "脱敏", false},
						{"docs_get_outline", "低 Token 读取脱敏大纲与工作表名", "脱敏", false},
						{"docs_read", "分段读取脱敏正文与同实体词组提示", "脱敏", false},
						{"docs_overwrite_file", "接收完整文件 → 还原明文 → 快照覆盖", "覆盖写入", true},
						{"docs_list_snapshots", "查询覆盖前本地历史快照与行级差异", "审计", false},
						{"docs_update_metadata", "写入文档本地标签与摘要备注", "元数据", false},
					}
					for i := 0; i < len(tools); i += 2 {
						ui.Row(ctx).Gap(10).AlignItems(ui.Stretch).AlignSelf(ui.Stretch).Children(func() {
							for j := i; j < i+2 && j < len(tools); j++ {
								t := tools[j]
								tBg, tFg := pal.subtle, pal.inkSecondary
								if t.write {
									tBg, tFg = pal.accentBg, pal.accentText
								}
								ui.Row(ctx).Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(9, 12).Gap(10).Radius(7).Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).Children(func() {
									ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
										ui.Text(ctx, t.name).Font(mygoui.MonoFont).FontSize(12).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
										ui.Text(ctx, t.desc).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
									})
									ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(tBg).AlignItems(ui.Center).Shrink(0).Children(func() {
										ui.Text(ctx, t.tag).FontSize(10).FontWeight(600).TextColor(tFg).SingleLine()
									})
								})
							}
						})
					}
				})
		})
	})
}

// -----------------------------------------------------------------------------
// Tab 3: 审计与快照 (Full-height Audit Timeline + Diff & Rollback Inspector)
// -----------------------------------------------------------------------------

func (c *controller) renderMCPAuditTab(ctx *ui.Context, audits []wd.AuditEntry) {
	ui.Row(ctx).Fill().Grow(1).MinHeight(0).AlignItems(ui.Stretch).Children(func() {
		c.renderAuditTimeline(ctx, audits)
		c.renderSnapshotInspectorPane(ctx, audits)
	})
}

// -----------------------------------------------------------------------------
// Tab 4: 安全策略 (Network, Overwrite, Snapshots & Privacy Boundaries)
// -----------------------------------------------------------------------------

func (c *controller) renderMCPPolicyTab(ctx *ui.Context, st wd.MCPStatus, cfg wd.MCPConfig, stats wd.ServiceStats) {
	if c.mcpPortDraft == "" {
		c.mcpPortDraft = strconv.Itoa(cfg.Port)
	}
	if c.mcpSnapDraft == "" {
		c.mcpSnapDraft = strconv.Itoa(cfg.SnapshotKeep)
	}
	policies := c.deps.Service.DirPolicies()
	workspaces := c.deps.Service.Workspaces()
	wsNameByID := make(map[string]string, len(workspaces))
	for _, ws := range workspaces {
		wsNameByID[ws.ID] = ws.Name
	}

	ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Background(pal.listBg).Children(func() {
		ui.Column(ctx).Padding(22, 28, 28, 28).Gap(18).AlignSelf(ui.Stretch).Children(func() {
			ui.Column(ctx).Gap(3).AlignSelf(ui.Stretch).Children(func() {
				ui.Text(ctx, "网络与安全").FontSize(19).FontWeight(700).TextColor(pal.inkPrimary)
				ui.Text(ctx, "统一管理 MCP 网络监听范围、整文件覆盖写入权限、快照留存策略与目录隔离边界").FontSize(12).TextColor(pal.inkMuted)
			})

			// Card 1: Network & Service Parameters
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.Globe()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, "网络与服务边界").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
					})

					ui.Row(ctx).Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(ctx, "允许局域网设备连接 (LAN)").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
							sub := "仅本机 127.0.0.1 可访问 · 开启后监听 0.0.0.0 并强制 Bearer Token 鉴权"
							if cfg.AllowLAN {
								sub = fmt.Sprintf("已监听 %s · 需携带 Bearer Token · 脱敏与隔离规则同等生效", st.ListenAddr)
							}
							ui.Text(ctx, sub).FontSize(11).TextColor(pal.inkMuted)
						})
						if cfg.AllowLAN && runtime.GOOS == "windows" {
							if obsidianButton(ctx.Key("mcp-lan-fw"), "放行防火墙", false).Height(26).Clicked() {
								go func() {
									if err := c.deps.Service.ConfigureMCPFirewall(); err != nil {
										c.showToast("防火墙配置失败：" + err.Error())
									} else {
										c.showToast(fmt.Sprintf("已为端口 %d 放行局域网入站连接", cfg.Port))
									}
								}()
							}
						}
						if obsidianToggle(ctx.Key("mcp-lan-sw"), cfg.AllowLAN, false).Clicked() {
							next := cfg
							next.AllowLAN = !next.AllowLAN
							_ = c.deps.Service.UpdateMCPConfig(next)
							if next.AllowLAN {
								if runtime.GOOS == "windows" {
									c.showToast("已开启局域网 MCP 连接（若其他设备无法访问请点击“放行防火墙”）")
								} else {
									c.showToast("已开启局域网 MCP 连接（若系统防火墙拦截请在系统设置中允许入站）")
								}
							} else {
								c.showToast("已切回仅本机 127.0.0.1 监听模式")
							}
						}
					})

					// Port & Snapshot retention form row
					ui.Row(ctx).Padding(10, 0, 0, 0).Gap(10).AlignItems(ui.Center).Wrap().BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(200).Gap(2).Children(func() {
							ui.Text(ctx, "监听端口与快照保留份数").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
							ui.Text(ctx, fmt.Sprintf("当前监听 %s · 每份文档保留最近 %d 份覆盖前快照", st.ListenAddr, cfg.SnapshotKeep)).FontSize(11).TextColor(pal.inkMuted)
						})
						ui.Text(ctx, "端口").FontSize(12).TextColor(pal.inkSecondary)
						pInp := field.Input(ctx.Key("mcp-port-inp"), &c.mcpPortDraft, field.InputProps{Size: theme.Small}).Width(80)
						if pInp.Changed() {
							c.invalidate()
						}
						ui.Text(ctx, "快照份数").FontSize(12).TextColor(pal.inkSecondary)
						sInp := field.Input(ctx.Key("mcp-snap-inp"), &c.mcpSnapDraft, field.InputProps{Size: theme.Small}).Width(64)
						if sInp.Changed() {
							c.invalidate()
						}
						if obsidianButton(ctx.Key("mcp-cfg-save"), "应用", true).Height(26).Clicked() {
							port, err1 := strconv.Atoi(strings.TrimSpace(c.mcpPortDraft))
							keep, err2 := strconv.Atoi(strings.TrimSpace(c.mcpSnapDraft))
							if err1 != nil || port < 1024 || port > 65535 {
								c.showToast("端口范围需在 1024 ~ 65535 之间")
							} else if err2 != nil || keep < 1 || keep > 200 {
								c.showToast("快照保留份数需在 1 ~ 200 之间")
							} else {
								next := cfg
								next.Port = port
								next.SnapshotKeep = keep
								_ = c.deps.Service.UpdateMCPConfig(next)
								c.showToast(fmt.Sprintf("已更新 MCP 端口 %d / 快照保留 %d 份", port, keep))
							}
						}
					})
				})

			// Card 2: Write & Snapshot Protection
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.ShieldCheck()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, "写入与快照保护").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						ui.Row(ctx).Height(21).Padding(0, 8).Radius(4).Background(pal.accentBg).Border(1, pal.accentBorder).AlignItems(ui.Center).Children(func() {
							ui.Text(ctx, "整文件传输覆盖模式").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
						})
					})

					ui.Row(ctx).Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(ctx, "允许 Agent 整文件覆盖写入").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
							ui.Text(ctx, "开启后 AI 传回完整脱敏文件，Fancun 本地自动还原可逆令牌并原子写盘；关闭后仅允许只读与检索").FontSize(11).TextColor(pal.inkMuted)
						})
						if obsidianToggle(ctx.Key("mcp-overwrite-sw"), cfg.AllowOverwrite, false).Clicked() {
							next := cfg
							next.AllowOverwrite = !next.AllowOverwrite
							_ = c.deps.Service.UpdateMCPConfig(next)
							if next.AllowOverwrite {
								c.showToast("已开启 Agent 整文件覆盖权限")
							} else {
								c.showToast("已切换为全局只读保护模式")
							}
						}
					})

					ui.Row(ctx).Padding(10, 0, 0, 0).Gap(12).AlignItems(ui.Center).BorderWidth(1, 0, 0, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Children(func() {
						ui.Column(ctx).Grow(1).MinWidth(0).Gap(2).Children(func() {
							ui.Text(ctx, "覆盖前强制留存本地快照").FontSize(13).FontWeight(500).TextColor(pal.inkPrimary)
							ui.Text(ctx, "快照独立存放在应用数据目录，不污染工作区文件夹，任何时候均可一键回滚").FontSize(11).TextColor(pal.inkMuted)
						})
						obsidianToggle(ctx.Key("mcp-snap-lock"), true, true)
					})
				})

			// Card 3: Directory Access Boundaries (full interactive management consolidated right here)
			ui.Column(ctx).
				Padding(18, 20).Gap(12).Radius(10).
				Background(pal.canvas).Border(1, pal.border).
				Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
				AlignSelf(ui.Stretch).
				Children(func() {
					ui.Row(ctx).Height(28).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
						ui.Icon(ctx, lucide.FolderLock()).Size(15, 15).TextColor(pal.accent)
						ui.Text(ctx, fmt.Sprintf("目录访问边界 (%d)", len(policies))).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).SingleLine()
						if obsidianButton(ctx.Key("add-pol-toggle"), "+ 添加目录规则", false).Height(26).Clicked() {
							c.addPolicyOpen = !c.addPolicyOpen
							c.invalidate()
						}
					})
					ui.Text(ctx, "点击任意目录的权限徽章可在「读写 · 脱敏 / 只读 · 脱敏 / 禁止 Agent 访问」间循环切换，也可在文档台目录树右键快速设置。").
						FontSize(12).TextColor(pal.inkMuted)

					if c.addPolicyOpen {
						ui.Column(ctx).Padding(12, 14).Gap(10).Radius(8).Background(pal.listBg).Border(1, pal.border).AlignSelf(ui.Stretch).Children(func() {
							ui.Row(ctx).Gap(10).AlignItems(ui.Center).Wrap().AlignSelf(ui.Stretch).Children(func() {
								inp := field.Input(ctx.Key("pol-rel-inp"), &c.addPolicyRel, field.InputProps{
									Size:        theme.Small,
									Placeholder: "相对目录路径（如 04_合同报价 或 09_账号与凭证）",
								}).Grow(1).MinWidth(240)
								if inp.Changed() {
									c.invalidate()
								}
								for _, acc := range []struct {
									v wd.DirAccess
									l string
								}{
									{wd.AccessDeny, "禁止访问"},
									{wd.AccessReadOnly, "只读 · 脱敏"},
									{wd.AccessReadWrite, "读写 · 脱敏"},
								} {
									if chipPill(ctx.Key("pol-acc-"+string(acc.v)), acc.l, c.addPolicyAccess == acc.v).Clicked() {
										c.addPolicyAccess = acc.v
										c.invalidate()
									}
								}
							})
							ui.Row(ctx).Gap(8).Justify(ui.End).AlignSelf(ui.Stretch).Children(func() {
								if obsidianButton(ctx.Key("pol-cancel"), "取消", false).Height(26).Clicked() {
									c.addPolicyOpen = false
									c.invalidate()
								}
								if obsidianButton(ctx.Key("pol-save"), "保存规则", true).Height(26).Clicked() {
									wsID := c.activeWorkspaceID
									if wsID == "" && len(workspaces) > 0 {
										wsID = workspaces[0].ID
									}
									if wsID == "" {
										c.showToast("请先挂载至少一个工作区")
									} else if _, err := c.deps.Service.SetDirPolicy(wsID, c.addPolicyRel, c.addPolicyAccess); err != nil {
										c.showToast(err.Error())
									} else {
										c.addPolicyRel = ""
										c.addPolicyOpen = false
										c.showToast("已保存目录访问规则")
									}
								}
							})
						})
					}

					if len(policies) == 0 {
						ui.Row(ctx).Padding(12, 14).Radius(7).Background(pal.listBg).Border(1, pal.border).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
							ui.Text(ctx, "当前所有已挂载目录默认采用「读写 · 脱敏」策略，暂无单独隔离目录。").FontSize(12).TextColor(pal.inkMuted)
						})
					} else {
						for _, pol := range policies {
							pol := pol
							wsLabel := wsNameByID[pol.WorkspaceID]
							if wsLabel == "" {
								wsLabel = pol.WorkspaceID
							}
							ui.Row(ctx.Key("pol-row-"+pol.ID)).
								Padding(9, 12).Gap(10).Radius(7).
								Background(pal.listBg).Border(1, pal.border).
								AlignItems(ui.Center).AlignSelf(ui.Stretch).
								Children(func() {
									ui.Icon(ctx, lucide.Folder()).Size(14, 14).TextColor(pal.inkSecondary).Shrink(0)
									ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
										ui.Text(ctx, pol.RelPath).FontSize(12.5).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
										ui.Text(ctx, wsLabel).FontSize(11).TextColor(pal.inkMuted).SingleLine().Ellipsis("…")
									})
									badgeLbl, badgeFg, badgeBg, badgeBd := dirAccessStyle(pol.Access)
									accBtn := ui.Row(ctx.Key("pol-cycle-"+pol.ID)).
										Height(24).Padding(0, 9).Radius(5).
										Background(badgeBg).Border(1, badgeBd).
										AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									accBtn.Children(func() {
										ui.Text(ctx, badgeLbl).FontSize(11).FontWeight(600).TextColor(badgeFg).SingleLine()
									})
									if accBtn.Clicked() {
										nextAcc := wd.AccessReadOnly
										if pol.Access == wd.AccessReadOnly {
											nextAcc = wd.AccessDeny
										} else if pol.Access == wd.AccessDeny {
											nextAcc = wd.AccessReadWrite
										}
										_, _ = c.deps.Service.SetDirPolicy(pol.WorkspaceID, pol.RelPath, nextAcc)
									}

									delBtn := ui.ButtonBase(ctx.Key("pol-del-"+pol.ID)).
										Size(24, 24).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if delBtn.Hovered() {
										delBtn.Background(pal.crimsonBg)
									}
									delBtn.Children(func() {
										ui.Icon(ctx, lucide.Trash2()).Size(13, 13).TextColor(pal.inkMuted)
									})
									if delBtn.Clicked() {
										_ = c.deps.Service.DeleteDirPolicy(pol.ID)
										c.showToast("已移除目录规则")
									}
								})
						}
					}
				})
		})
	})
}

func (c *controller) exportAstrorderPluginZIPDialog() {
	if c.deps.Service == nil {
		return
	}
	defPath := wd.AstrorderPluginZIPFilename
	if dir, err := c.deps.Service.EnsureAstrorderPluginMaterialized(); err == nil && dir != "" {
		defPath = filepath.Join(filepath.Dir(dir), wd.AstrorderPluginZIPFilename)
	}
	win := c.currentWindow()
	go func() {
		dest, err := mygo.Dialog.Save(mygo.SaveDialogOptions{
			Parent:      win,
			Title:       "导出星序外部插件包（不含明文 Token）",
			DefaultPath: defPath,
			Filters: []mygo.FileFilter{
				{Name: "星序插件包 (*.zip)", Extensions: []string{"zip"}},
			},
		})
		if err != nil || strings.TrimSpace(dest) == "" {
			return
		}
		if err := c.deps.Service.ExportAstrorderPluginZIP(dest); err != nil {
			c.showToast("导出插件包失败：" + err.Error())
			return
		}
		c.showToast("已导出星序插件包：" + filepath.Base(dest))
	}()
}

func (c *controller) renderCopyableMonoRow(ctx *ui.Context, key, label, value, toast string) {
	ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		ui.Text(ctx, label).FontSize(11).FontWeight(500).TextColor(pal.inkMuted).Width(44).Shrink(0)
		ui.Row(ctx).Height(28).Padding(0, 8).Radius(5).Background(pal.subtle).Border(1, pal.border).AlignItems(ui.Center).Grow(1).MinWidth(0).Children(func() {
			ui.Text(ctx, value).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
		})
		cp := ui.ButtonBase(ctx.Key(key+"-cp")).Size(28, 28).Radius(5).Border(1, pal.border).Background(pal.canvas).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
		if cp.Hovered() {
			cp.Background(pal.subtle)
		}
		cp.Children(func() { ui.Icon(ctx, lucide.Copy()).Size(12, 12).TextColor(pal.inkSecondary) })
		if cp.Clicked() {
			c.copyText(value, toast)
		}
	})
}

func (c *controller) renderAuditTimeline(ctx *ui.Context, audits []wd.AuditEntry) {
	q := strings.ToLower(strings.TrimSpace(c.auditSearch))
	filtered := make([]wd.AuditEntry, 0, len(audits))
	for _, a := range audits {
		switch c.auditFilter {
		case "overwrite":
			if a.Tool != "docs_overwrite_file" && a.Tool != "rollback_snapshot" {
				continue
			}
		case "read":
			if a.Tool != "docs_read" && a.Tool != "docs_search" && a.Tool != "docs_list_tree" && a.Tool != "docs_list_workspaces" && a.Tool != "docs_get_outline" {
				continue
			}
		case "denied":
			if a.Status != "denied" && a.Status != "error" {
				continue
			}
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(a.TargetDisplay), q) &&
			!strings.Contains(strings.ToLower(a.ClientName), q) &&
			!strings.Contains(strings.ToLower(a.Tool), q) &&
			!strings.Contains(strings.ToLower(a.Detail), q) {
			continue
		}
		filtered = append(filtered, a)
	}

	ui.Column(ctx).
		Grow(58).MinWidth(0).FillHeight().
		Background(pal.canvas).
		BorderWidth(0, 1, 0, 0).BorderColor(pal.border).
		Children(func() {
			// Sticky filter bar
			ui.Row(ctx).
				Height(48).Padding(0, 18).Gap(6).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					tabs := []struct {
						id    string
						label string
					}{
						{"all", fmt.Sprintf("全部 (%d)", len(audits))},
						{"overwrite", "文件覆盖"},
						{"read", "读取检索"},
						{"denied", "已拦截"},
					}
					for _, tb := range tabs {
						if chipPill(ctx.Key("af-"+tb.id), tb.label, c.auditFilter == tb.id).Clicked() {
							c.auditFilter = tb.id
							c.invalidate()
						}
					}
					ui.Box(ctx).Grow(1).MinWidth(8)
					inp := field.Input(ctx.Key("audit-search"), &c.auditSearch, field.InputProps{
						Size:        theme.Small,
						Placeholder: "过滤文件名 / 客户端 / 工具…",
						Prefix:      lucide.Search(),
					}).Width(210)
					if inp.Changed() {
						c.invalidate()
					}
				})

			// Timeline list
			ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Children(func() {
				ui.Column(ctx).AlignSelf(ui.Stretch).Children(func() {
					if len(filtered) == 0 {
						ui.Column(ctx).Padding(56, 20).AlignItems(ui.Center).Gap(8).AlignSelf(ui.Stretch).Children(func() {
							ui.Icon(ctx, lucide.ScrollText()).Size(28, 28).TextColor(pal.borderStrong)
							ui.Text(ctx, "暂无匹配的 MCP 审计记录").FontSize(13).TextColor(pal.inkSecondary)
							ui.Text(ctx, "AI 客户端发起读取、脱敏或覆盖调用后，所有审计轨迹都将实时记录在此。").
								FontSize(12).TextColor(pal.inkMuted)
						})
						return
					}

					for _, a := range filtered {
						a := a
						selected := c.selectedAuditID == a.ID
						isDenied := a.Status == "denied" || a.Status == "error"
						isOverwrite := a.Tool == "docs_overwrite_file"

						row := ui.Column(ctx.Key("aud-"+a.ID)).
							Padding(11, 18).Gap(5).AlignSelf(ui.Stretch).
							BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Cursor(ui.CursorPointer)
						if selected {
							row.Background(pal.selected).BorderWidth(0, 0, 1, 3).BorderColor(pal.accent)
						} else if isDenied {
							row.Background(pal.crimsonBg)
						} else if row.Hovered() {
							row.Background(pal.listBg)
						}

						row.Children(func() {
							ui.Row(ctx).Gap(7).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
								ui.Text(ctx, formatAuditTime(a.Timestamp)).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()

								ui.Row(ctx).Height(19).Padding(0, 6).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(ctx, a.ClientName).FontSize(11).FontWeight(500).TextColor(pal.inkSecondary).SingleLine()
								})

								tBg, tFg := pal.subtle, pal.inkPrimary
								if isDenied {
									tBg, tFg = pal.crimsonBg, pal.crimson
								} else if isOverwrite {
									tBg, tFg = pal.accentBg, pal.accentText
								}
								ui.Row(ctx).Height(19).Padding(0, 6).Radius(4).Background(tBg).AlignItems(ui.Center).Shrink(0).Children(func() {
									ui.Text(ctx, a.Tool).Font(mygoui.MonoFont).FontSize(11).FontWeight(500).TextColor(tFg).SingleLine()
								})

								ui.Text(ctx, a.TargetDisplay).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

								if isOverwrite && a.SnapshotID != "" {
									rb := ui.Row(ctx.Key("aud-rb-"+a.ID)).Height(22).Padding(0, 8).Radius(4).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Cursor(ui.CursorPointer).Shrink(0)
									if rb.Hovered() {
										rb.Background(pal.accentBg).BorderColor(pal.accentBorder)
									}
									rb.Children(func() {
										ui.Text(ctx, "一键回滚").FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
									})
									if rb.Clicked() {
										if _, err := c.deps.Service.RollbackSnapshot(a.SnapshotID); err != nil {
											c.showToast("回滚失败：" + err.Error())
										} else {
											c.showToast("已恢复覆盖前快照 #" + a.SnapshotID)
										}
									}
								}
							})

							ui.Row(ctx).Gap(8).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
								detailColor := pal.inkSecondary
								if isDenied {
									detailColor = pal.crimson
								}
								ui.Text(ctx, a.Detail).FontSize(12).TextColor(detailColor).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
								if a.RedactedCount > 0 {
									ui.Text(ctx, fmt.Sprintf("脱敏 %d 处", a.RedactedCount)).FontSize(11).FontWeight(500).TextColor(pal.amber).SingleLine()
								}
								if a.RestoredCount > 0 {
									ui.Text(ctx, fmt.Sprintf("还原 %d 处", a.RestoredCount)).FontSize(11).FontWeight(500).TextColor(pal.accentText).SingleLine()
								}
							})
						})

						if row.Clicked() {
							c.selectedAuditID = a.ID
							c.invalidate()
						}
					}
				})
			})
		})
}

func (c *controller) renderSnapshotInspectorPane(ctx *ui.Context, audits []wd.AuditEntry) {
	var activeSnap *wd.OverwriteSnapshot
	if c.selectedAuditID != "" {
		for _, a := range audits {
			if a.ID == c.selectedAuditID && a.SnapshotID != "" {
				if snap, ok := c.deps.Service.GetSnapshot(a.SnapshotID); ok {
					activeSnap = &snap
				}
				break
			}
		}
	}
	if activeSnap == nil {
		if allSnaps := c.deps.Service.SnapshotsForDoc(""); len(allSnaps) > 0 {
			s := allSnaps[0]
			activeSnap = &s
		}
	}

	ui.Column(ctx).
		Grow(42).MinWidth(0).FillHeight().
		Background(pal.listBg).
		Children(func() {
			// Header height matches left timeline sticky filter bar (48px) for crisp continuous alignment
			ui.Row(ctx).
				Height(48).Padding(0, 18).Gap(7).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).AlignSelf(ui.Stretch).Shrink(0).
				Children(func() {
					ui.Icon(ctx, lucide.History()).Size(14, 14).TextColor(pal.inkPrimary)
					ui.Text(ctx, "整文件覆盖回执与差异对比").FontSize(14).FontWeight(600).TextColor(pal.inkPrimary)
				})

			ui.Column(ctx).Grow(1).MinHeight(0).Padding(14, 18, 16, 18).Gap(12).AlignSelf(ui.Stretch).Children(func() {
				if activeSnap == nil {
					ui.Column(ctx).
						Grow(1).Padding(28, 20).Gap(10).Radius(10).
						Background(pal.canvas).Border(1, pal.border).
						AlignItems(ui.Center).Justify(ui.Center).AlignSelf(ui.Stretch).
						Children(func() {
							ui.Icon(ctx, lucide.FileDiff()).Size(28, 28).TextColor(pal.borderStrong)
							ui.Text(ctx, "暂无整文件覆盖快照").FontSize(13).FontWeight(600).TextColor(pal.inkSecondary)
							ui.Text(ctx, "当 AI 调用 docs_overwrite_file 覆盖文档时，Fancun 会自动还原明文并在此保留覆盖前快照与逐行差异，支持随时一键回滚。").
								FontSize(12).TextColor(pal.inkMuted).MaxWidth(340)
						})
					return
				}

				snap := *activeSnap
				ui.Column(ctx).
					Grow(1).MinHeight(0).Padding(14, 16).Gap(10).Radius(10).
					Background(pal.canvas).Border(1, pal.border).
					Shadow(0, 1, 3, 0, ui.RGBA(28, 25, 23, 0.04)).
					AlignSelf(ui.Stretch).
					Children(func() {
						ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
							ui.Text(ctx, snap.FileName).FontSize(14).FontWeight(600).TextColor(pal.inkPrimary).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
							ui.Row(ctx).Height(20).Padding(0, 7).Radius(4).Background(pal.subtle).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, "#"+snap.ID).Font(mygoui.MonoFont).FontSize(11).TextColor(pal.inkMuted).SingleLine()
							})
						})

						ui.Column(ctx).Padding(10, 12).Gap(4).Radius(7).Background(pal.listBg).Border(1, pal.border).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
							ui.Text(ctx, fmt.Sprintf("① %s 上传完整脱敏文件（%s → %s）", snap.ClientName, wd.FormatBytes(snap.BeforeBytes), wd.FormatBytes(snap.AfterBytes))).
								FontSize(12).TextColor(pal.inkPrimary)
							step2 := fmt.Sprintf("② 全局词典自动还原 %d 处真实明文", snap.RestoredTokens)
							if snap.BlockedSecrets > 0 {
								step2 += fmt.Sprintf("（拦截 %d 处高危密钥）", snap.BlockedSecrets)
							}
							ui.Text(ctx, step2).FontSize(12).TextColor(pal.accentText)
							ui.Text(ctx, fmt.Sprintf("③ 原文件已备份至快照 #%s 并原子覆盖（+%d / -%d 行）", snap.ID, snap.AddedLines, snap.RemovedLines)).
								FontSize(12).TextColor(pal.inkSecondary)
						})

						ui.Scroll(ctx).Grow(1).MinHeight(0).Radius(7).Border(1, pal.border).Background(pal.canvas).AlignSelf(ui.Stretch).Children(func() {
							ui.Column(ctx).AlignSelf(ui.Stretch).Children(func() {
								if strings.TrimSpace(snap.DiffPreview) == "" {
									ui.Text(ctx, "二进制文件或无文本行变化（已保存完整原始字节备份）。").FontSize(12).TextColor(pal.inkMuted).Padding(12, 14)
								} else {
									for _, line := range strings.Split(snap.DiffPreview, "\n") {
										bg := pal.canvas
										fg := pal.inkSecondary
										switch {
										case strings.HasPrefix(line, "+"):
											bg = pal.diffAddBg
											fg = pal.diffAddText
										case strings.HasPrefix(line, "-"):
											bg = pal.diffDelBg
											fg = pal.diffDelText
										case strings.HasPrefix(line, "@@"):
											bg = pal.subtle
											fg = pal.inkMuted
										}
										ui.Row(ctx).Padding(2, 10).Background(bg).AlignSelf(ui.Stretch).Children(func() {
											ui.Text(ctx, line).Font(mygoui.MonoFont).FontSize(11).TextColor(fg)
										})
									}
								}
							})
						})

						ui.Row(ctx).Gap(8).AlignSelf(ui.Stretch).Shrink(0).Children(func() {
							if obsidianButton(ctx.Key("snap-rollback-main"), "恢复覆盖前快照", true).Clicked() {
								if _, err := c.deps.Service.RollbackSnapshot(snap.ID); err != nil {
									c.showToast("回滚失败：" + err.Error())
								} else {
									c.showToast("已恢复覆盖前快照 #" + snap.ID)
								}
							}
							if obsidianButton(ctx.Key("snap-open-doc"), "打开当前文件", false).Clicked() {
								if doc, ok := c.deps.Service.GetDocument(snap.DocID); ok {
									c.openDocumentPrimary(doc)
								} else {
									c.showToast("目标文档不在当前索引中")
								}
							}
						})
					})
			})
		})
}

func (c *controller) renderAgentIntegrationCard(ctx *ui.Context, ag wd.AgentIntegrationStatus) {
	borderCol := pal.border
	bgCol := pal.listBg
	if ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled {
		borderCol = pal.accentBorder
		bgCol = pal.canvas
	} else if ag.Detected {
		bgCol = pal.canvas
	}

	ui.Column(ctx.Key("ag-card-"+ag.ID)).
		Grow(1).MinWidth(0).AlignSelf(ui.Stretch).Padding(11, 13).Gap(8).Radius(8).
		Background(bgCol).Border(1, borderCol).Justify(ui.SpaceBetween).
		Children(func() {
			// Top row: Name + Vendor + Region/Detected badges
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				dotCol := pal.inkMuted
				if ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled {
					dotCol = pal.statusDot
				} else if ag.Detected {
					dotCol = pal.accent
				}
				ui.Box(ctx).Size(7, 7).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(ctx, ag.Name).FontSize(13).FontWeight(600).TextColor(pal.inkPrimary).SingleLine()
				ui.Text(ctx, ag.Vendor).FontSize(11).TextColor(pal.inkMuted).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

				regBg := pal.subtle
				regFg := pal.inkSecondary
				if ag.Region == "domestic" {
					regBg = pal.accentBg
					regFg = pal.accentText
				}
				ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(regBg).AlignItems(ui.Center).Shrink(0).Children(func() {
					ui.Text(ctx, ag.RegionLabel).FontSize(10).FontWeight(500).TextColor(regFg).SingleLine()
				})
				if ag.Detected {
					ui.Row(ctx).Height(18).Padding(0, 6).Radius(4).Background(pal.emeraldBg).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Text(ctx, "已检测").FontSize(10).FontWeight(600).TextColor(pal.statusDot).SingleLine()
					})
				}
			})

			// Bottom row: Status text + Install/Update/Remove buttons
			ui.Row(ctx).Gap(6).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
				statusText := "未接入 · 点击即可写入配置与 Skill"
				statusColor := pal.inkMuted
				btnLabel := "一键安装"
				btnPrimary := ag.Detected
				switch {
				case ag.MCPInstalled && ag.MCPUpToDate && ag.SkillInstalled:
					statusText = "MCP ✓ · Skill ✓（已同步最新凭证）"
					statusColor = pal.statusDot
					btnLabel = "重新同步"
					btnPrimary = false
				case ag.MCPInstalled && !ag.MCPUpToDate:
					statusText = "MCP 凭证已变更 · 建议点击更新"
					statusColor = pal.amber
					btnLabel = "更新配置"
					btnPrimary = true
				case ag.MCPInstalled && !ag.SkillInstalled:
					statusText = "MCP ✓ · 缺少 Skill"
					statusColor = pal.amber
					btnLabel = "补齐 Skill"
					btnPrimary = true
				case !ag.MCPInstalled && ag.SkillInstalled:
					statusText = "Skill ✓ · 未写入 MCP"
					statusColor = pal.amber
					btnLabel = "补齐 MCP"
					btnPrimary = true
				}
				ui.Text(ctx, statusText).FontSize(11).TextColor(statusColor).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")

				if obsidianButton(ctx.Key("ag-inst-"+ag.ID), btnLabel, btnPrimary).Height(24).Clicked() {
					if _, err := c.deps.Service.InstallAgentIntegration(ag.ID); err != nil {
						c.showToast(fmt.Sprintf("%s 接入失败：%s", ag.Name, err.Error()))
					} else {
						c.refreshMCPAgents()
						c.showToast(fmt.Sprintf("已为 %s 自动安装 MCP 与 Skill（重启 Agent 后生效）", ag.Name))
					}
					c.invalidate()
				}
				if ag.MCPInstalled || ag.SkillInstalled {
					if obsidianButton(ctx.Key("ag-rm-"+ag.ID), "移除", false).Height(24).Clicked() {
						if _, err := c.deps.Service.UninstallAgentIntegration(ag.ID); err != nil {
							c.showToast(fmt.Sprintf("移除 %s 失败：%s", ag.Name, err.Error()))
						} else {
							c.refreshMCPAgents()
							c.showToast(fmt.Sprintf("已移除 %s 的工作文档 MCP 与 Skill", ag.Name))
						}
						c.invalidate()
					}
				}
			})
		})
}

func maskSecretToken(tok string) string {
	if len(tok) <= 12 {
		return "••••••••••••"
	}
	return tok[:9] + "••••••••••••" + tok[len(tok)-4:]
}

func formatAuditTime(unix int64) string {
	if unix <= 0 {
		return "--:--:--"
	}
	return time.Unix(unix, 0).Format("15:04:05")
}
