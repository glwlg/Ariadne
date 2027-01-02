package workdocsui

import (
	"fmt"

	"fancun/internal/mygoui"
	"fancun/internal/mygoui/lucide"
	wd "fancun/internal/workdocs"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	c.openSnifferModalWithCandidates(cands)
}

func (c *controller) openSnifferModalWithCandidates(cands []wd.SniffedCandidate) {
	if len(cands) == 0 {
		return
	}
	c.sniffCandidates.Set(append([]wd.SniffedCandidate(nil), cands...))
	pre := make([]int, 0, min(12, len(cands)))
	for i := 0; i < len(cands) && i < 12; i++ {
		pre = append(pre, i)
	}
	c.sniffSelected.Replace(pre...)
	c.sniffModalOpen.Set(true)
}

func (c *controller) closeSnifferModal() {
	if !c.sniffModalOpen.Peek() {
		return
	}
	c.sniffModalOpen.Set(false)
	c.sniffCandidates.Set(nil)
	c.sniffSelected.Clear()
}

func (c *controller) applySniffedCandidates() {
	if c.deps.Service == nil {
		return
	}
	cands := c.sniffCandidates.Peek()
	added := 0
	for i, cand := range cands {
		if !c.sniffSelected.PeekHas(i) {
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

func (c *controller) renderSnifferModal() {
	ui.Dialog(c.sniffModalOpen, func(panel ui.Element) {
		panel.Style(
			s.Width(640),
			s.MaxHeight(580),
			s.Padding(0),
			s.Gap(0),
			s.Radius(12),
			s.Background(pal.canvas),
			s.BorderWidth(1),
			s.BorderColor(pal.borderStrong),
			s.Shadow(s.BoxShadow{Y: 16, Blur: 40, Color: s.RGBA(28, 25, 23, 0.22)}),
			s.Overflow(s.Clip),
		)

		// Header
		ui.Row().Style(
			s.Padding(15, 18, 13, 18), s.Gap(10), s.Align(s.Center),
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			ui.Row().Style(
				s.Width(30), s.Height(30), s.Radius(8),
				s.Background(pal.accentBg), s.BorderWidth(1), s.BorderColor(pal.accentBorder),
				s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
			).Children(func() {
				ui.Icon(lucide.Radar()).Style(s.Width(15), s.Height(15), s.TextColor(pal.accentText))
			})
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(func() string {
					return fmt.Sprintf("发现 %d 个高频候选敏感词（离线自动嗅探）", len(c.sniffCandidates.Get()))
				}).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(pal.inkPrimary), s.NoWrap(true))
				ui.Text("已自动分配语义代号，勾选确认后立即在所有工作区与脱敏场景生效").Style(s.FontSize(11), s.TextColor(pal.inkMuted), s.NoWrap(true))
			})
			ui.ButtonBase().Style(
				s.Width(26), s.Height(26), s.Radius(5),
				s.Align(s.Center), s.Justify(s.Center), s.Cursor(s.CursorPointer), s.NoShrink(true),
				s.Hover(s.Background(pal.hover)),
			).OnClick(c.closeSnifferModal).Children(func() {
				ui.Icon(lucide.X()).Style(s.Width(14), s.Height(14), s.TextColor(pal.inkSecondary))
			})
		})

		// Scrollable candidate list
		type indexedCand struct {
			idx  int
			cand wd.SniffedCandidate
		}
		indexedMemo := ui.NewMemoFunc(func() []indexedCand {
			list := c.sniffCandidates.Get()
			out := make([]indexedCand, len(list))
			for i, cand := range list {
				out[i] = indexedCand{idx: i, cand: cand}
			}
			return out
		}, nil)

		ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(180)).Children(func() {
			ui.Column().Style(s.Padding(12, 16), s.Gap(6), s.AlignSelf(s.Stretch)).Children(func() {
				ui.For(indexedMemo, func(it indexedCand) int { return it.idx }, func(it indexedCand) {
					idx := it.idx
					cand := it.cand
					ui.Row().Style(
						s.Padding(8, 12), s.Gap(10), s.Radius(7), s.BorderWidth(1),
						s.Align(s.Center), s.Cursor(s.CursorPointer), s.AlignSelf(s.Stretch),
						s.Dynamic(func() s.Attr {
							if c.sniffSelected.Has(idx) {
								return s.Of(s.Background(pal.accentBg), s.BorderColor(pal.accentBorder))
							}
							return s.Of(s.Background(pal.listBg), s.BorderColor(pal.border), s.Hover(s.Background(pal.hover)))
						}),
					).OnClick(func() {
						c.sniffSelected.Toggle(idx)
					}).Children(func() {
						ui.Row().Style(
							s.Width(16), s.Height(16), s.Radius(4), s.BorderWidth(1),
							s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
							s.Dynamic(func() s.Attr {
								if c.sniffSelected.Has(idx) {
									return s.Of(s.Background(pal.accent), s.BorderColor(pal.accent))
								}
								return s.Of(s.Background(pal.canvas), s.BorderColor(pal.borderStrong))
							}),
						).Children(func() {
							ui.Show(func() bool { return c.sniffSelected.Has(idx) }, func() {
								ui.Icon(lucide.Check()).Style(s.Width(11), s.Height(11), s.TextColor(pal.white))
							})
						})
						ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
							ui.Text(cand.Plaintext).Style(s.FontSize(12.5), s.FontWeight(s.Semibold), s.TextColor(pal.inkPrimary), s.NoWrap(true), s.Ellipsis("…"))
							ui.Text(fmt.Sprintf("%s · 命中 %d 次 · %s", wd.CategoryDisplayName(cand.Category), cand.HitCount, cand.SampleSource)).
								Style(s.FontSize(10.5), s.TextColor(pal.inkMuted), s.NoWrap(true), s.Ellipsis("…"))
						})
						ui.Row().Style(
							s.Height(22), s.Padding(0, 8), s.Radius(5),
							s.Background(pal.canvas), s.BorderWidth(1), s.BorderColor(pal.border),
							s.Align(s.Center), s.NoShrink(true),
						).Children(func() {
							ui.Text("⟪"+cand.SuggestedAlias+"⟫").Style(s.Font(mygoui.MonoFont), s.FontSize(11), s.FontWeight(s.Semibold), s.TextColor(pal.accentText), s.NoWrap(true))
						})
					})
				})
			})
		})

		// Footer
		ui.Row().Style(
			s.Padding(12, 18), s.Gap(8), s.Align(s.Center),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(pal.border), s.NoShrink(true), s.AlignSelf(s.Stretch),
		).Children(func() {
			wdButton("全选", false, func() {
				cands := c.sniffCandidates.Peek()
				all := make([]int, len(cands))
				for i := range cands {
					all[i] = i
				}
				c.sniffSelected.Replace(all...)
			}, s.Height(28))
			wdButton("清空", false, func() {
				c.sniffSelected.Clear()
			}, s.Height(28))
			ui.Box().Style(s.Grow(1))
			wdButton("暂不启用", false, c.closeSnifferModal, s.Height(28))
			wdButtonDyn(
				func() string {
					return fmt.Sprintf("一键启用 (%d)", c.sniffSelected.Len())
				},
				func() bool { return true },
				func() bool { return c.sniffSelected.Len() == 0 },
				c.applySniffedCandidates,
				s.Height(28),
			)
		})
	})
}
