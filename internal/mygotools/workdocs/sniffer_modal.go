package workdocsui

import (
	"fmt"

	"fancun/internal/mygoui"
	wd "fancun/internal/workdocs"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
)

func (c *controller) openSnifferModal(wsID string) {
	if c.deps.Service == nil {
		return
	}
	cands := c.deps.Service.SniffWorkspaceCandidates(wsID, 24)
	if len(cands) == 0 {
		c.showToast("未在当前目录发现新的高频候选敏感词")
		return
	}
	c.sniffCandidates = cands
	c.sniffSelected = make(map[int]bool, len(cands))
	for i := range cands {
		c.sniffSelected[i] = i < 12 // auto-preselect top 12 highest-frequency candidates
	}
	c.sniffModalOpen = true
	c.invalidate()
}

func (c *controller) closeSnifferModal() {
	if !c.sniffModalOpen {
		return
	}
	c.sniffModalOpen = false
	c.sniffCandidates = nil
	c.sniffSelected = nil
	c.invalidate()
}

func (c *controller) applySniffedCandidates() {
	if c.deps.Service == nil {
		return
	}
	added := 0
	for i, cand := range c.sniffCandidates {
		if !c.sniffSelected[i] {
			continue
		}
		if _, err := c.deps.Service.AddRedactionEntryWithOptions(cand.Plaintext, cand.Category, cand.SuggestedAlias, "personal", true); err == nil {
			added++
		}
	}
	c.closeSnifferModal()
	if added > 0 {
		c.showToast(fmt.Sprintf("已一键启用 %d 条高频语义脱敏词条", added))
	}
}

func (c *controller) renderSnifferModal(ctx *ui.Context) {
	if !c.sniffModalOpen || len(c.sniffCandidates) == 0 {
		return
	}
	selectedCount := 0
	for i := range c.sniffCandidates {
		if c.sniffSelected[i] {
			selectedCount++
		}
	}

	backdrop := ui.Row(ctx.Key("sniff-backdrop")).
		Absolute().Top(0).Left(0).Right(0).Bottom(0).
		Background(ui.RGBA(28, 25, 23, 0.36)).
		AlignItems(ui.Center).Justify(ui.Center)
	backdrop.Children(func() {
		modal := ui.Column(ctx.Key("sniff-modal")).
			Width(640).MaxHeight(560).Radius(12).
			Background(pal.canvas).Border(1, pal.borderStrong).
			Shadow(0, 16, 40, 0, ui.RGBA(28, 25, 23, 0.22)).
			Clip()
		modal.Children(func() {
			// Header
			ui.Row(ctx).
				Padding(15, 18, 13, 18).Gap(10).AlignItems(ui.Center).
				BorderWidth(0, 0, 1, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					ui.Row(ctx).Size(30, 30).Radius(8).Background(pal.accentBg).Border(1, pal.accentBorder).
						AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
						ui.Icon(ctx, lucide.Radar()).Size(15, 15).TextColor(pal.accentText)
					})
					ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
						ui.Text(ctx, fmt.Sprintf("发现 %d 个高频候选敏感词（离线自动嗅探）", len(c.sniffCandidates))).FontSize(14).FontWeight(700).TextColor(pal.inkPrimary).SingleLine()
						ui.Text(ctx, "已自动分配语义定界符代号，勾选确认后立即全场景生效").FontSize(11).TextColor(pal.inkMuted).SingleLine()
					})
					closeX := ui.ButtonBase(ctx.Key("sniff-close-x")).Size(26, 26).Radius(5).AlignItems(ui.Center).Justify(ui.Center).Cursor(ui.CursorPointer)
					if closeX.Hovered() {
						closeX.Background(pal.hover)
					}
					closeX.Children(func() { ui.Icon(ctx, lucide.X()).Size(14, 14).TextColor(pal.inkSecondary) })
					if closeX.Clicked() {
						c.closeSnifferModal()
					}
				})

			// Scrollable candidate list
			ui.Scroll(ctx).Fill().Grow(1).MinHeight(0).Padding(12, 16).Children(func() {
				ui.Column(ctx).Gap(6).AlignSelf(ui.Stretch).Children(func() {
					for i, cand := range c.sniffCandidates {
						i, cand := i, cand
						checked := c.sniffSelected[i]
						row := ui.Row(ctx.Key(fmt.Sprintf("sniff-row-%d", i))).
							Padding(8, 12).Gap(10).Radius(7).
							Background(pal.listBg).Border(1, pal.border).
							AlignItems(ui.Center).Cursor(ui.CursorPointer).AlignSelf(ui.Stretch)
						if checked {
							row.Background(pal.accentBg).BorderColor(pal.accentBorder)
						}
						row.Children(func() {
							boxBg, boxBr := pal.canvas, pal.borderStrong
							if checked {
								boxBg, boxBr = pal.accent, pal.accent
							}
							ui.Row(ctx).Size(16, 16).Radius(4).Background(boxBg).Border(1, boxBr).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								if checked {
									ui.Icon(ctx, lucide.Check()).Size(11, 11).TextColor(pal.white)
								}
							})
							ui.Column(ctx).Grow(1).MinWidth(0).Gap(1).Children(func() {
								ui.Text(ctx, cand.Plaintext).FontSize(12.5).FontWeight(600).TextColor(pal.inkPrimary).SingleLine().Ellipsis("…")
								ui.Text(ctx, fmt.Sprintf("%s · 命中 %d 次 · %s", wd.CategoryDisplayName(cand.Category), cand.HitCount, cand.SampleSource)).
									FontSize(10.5).TextColor(pal.inkMuted).SingleLine()
							})
							ui.Row(ctx).Height(22).Padding(0, 8).Radius(5).Background(pal.canvas).Border(1, pal.border).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(ctx, "⟪"+cand.SuggestedAlias+"⟫").Font(mygoui.MonoFont).FontSize(11).FontWeight(600).TextColor(pal.accentText).SingleLine()
							})
						})
						if row.Clicked() {
							c.sniffSelected[i] = !checked
							c.invalidate()
						}
					}
				})
			})

			// Footer
			ui.Row(ctx).
				Padding(12, 18).Gap(8).AlignItems(ui.Center).
				BorderWidth(1, 0, 0, 0).BorderColor(pal.border).Shrink(0).
				Children(func() {
					if obsidianButton(ctx.Key("sniff-sel-all"), "全选", false).Height(28).Clicked() {
						for i := range c.sniffCandidates {
							c.sniffSelected[i] = true
						}
						c.invalidate()
					}
					if obsidianButton(ctx.Key("sniff-sel-none"), "清空", false).Height(28).Clicked() {
						for i := range c.sniffCandidates {
							c.sniffSelected[i] = false
						}
						c.invalidate()
					}
					ui.Box(ctx).Grow(1)
					if obsidianButton(ctx.Key("sniff-cancel"), "暂不启用", false).Height(28).Clicked() {
						c.closeSnifferModal()
					}
					if obsidianButton(ctx.Key("sniff-apply"), fmt.Sprintf("一键启用 (%d)", selectedCount), true).Height(28).Clicked() {
						c.applySniffedCandidates()
					}
				})
		})
	})
}
