package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/jmurray2011/testease/internal/browse"
	"github.com/jmurray2011/testease/internal/readout"
	"github.com/jmurray2011/testease/internal/record"
)

// cellVerdict is what a matrix run's judged cells came to, as the Runs list
// shows it in place of "not judged".
type cellVerdict struct {
	text string
	kind pillKind
}

// matrixVerdict reads a matrix run's cells and says what the judged ones came
// to. It is false when no cell has a verdict.
func matrixVerdict(dir string) (cellVerdict, bool) {
	d, err := browse.Open(dir)
	if err != nil {
		return cellVerdict{}, false
	}
	cells := readout.MatrixCells(d, false)
	passed, failed := 0, 0
	for _, c := range cells {
		switch {
		case !c.Present:
		case c.Outcome == readout.Passed:
			passed++
		case c.Outcome == readout.Failed:
			failed++
		}
	}
	if passed+failed == 0 {
		return cellVerdict{}, false
	}
	var parts []string
	if passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	kind := pillGood
	if failed > 0 {
		kind = pillBad
	}
	return cellVerdict{text: "cells: " + strings.Join(parts, ", "), kind: kind}, true
}

// Sizes of the grid.
const (
	heatTileW  = 116
	heatTileH  = 38
	heatLabelW = 110
	// heatLabelMax is as wide as the side labels get before they are cut.
	heatLabelMax = 240
)

// heatmapView draws a matrix run's grid. A tapped cell opens its record.
type heatmapView struct {
	h       readout.Heatmap
	cells   []readout.MatrixCell
	dir     string
	summary *widget.Label
	onOpen  func(dir string)
	content fyne.CanvasObject
}

func newHeatmapView(d browse.Detail, m *record.Matrix, onOpen func(string)) *heatmapView {
	cells := readout.MatrixCells(d, readout.StatusOf(d.Run) == readout.StatusRunning)
	v := &heatmapView{h: readout.BuildHeatmap(m, cells), cells: cells, dir: d.Dir, onOpen: onOpen}
	v.summary = widget.NewLabel(readout.Tally(cells))

	axisNote := ""
	if v.h.RowAxis != "" {
		axisNote = v.h.RowAxis + " down the side"
		if len(v.h.ColAxes) > 0 {
			axisNote += ", " + strings.Join(v.h.ColAxes, " · ") + " across"
		}
	}
	labelW := float32(heatLabelW)
	pad := 2*theme.InnerPadding() + theme.Padding()
	for _, t := range append([]string{v.h.RowAxis}, v.h.Rows...) {
		if t == "" {
			continue
		}
		labelW = max(labelW, fyne.MeasureText(t, theme.TextSize(), fyne.TextStyle{Monospace: true}).Width+pad)
	}
	labelW = min(labelW, heatLabelMax)
	corner := widget.NewLabelWithStyle(v.h.RowAxis, fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	corner.Truncation = fyne.TextTruncateEllipsis
	header := []fyne.CanvasObject{sized(labelW, heatTileH, corner)}
	for _, c := range v.h.Cols {
		l := widget.NewLabelWithStyle(c, fyne.TextAlignCenter, fyne.TextStyle{Monospace: true})
		l.Truncation = fyne.TextTruncateEllipsis
		header = append(header, sized(heatTileW, heatTileH, l))
	}
	grid := container.NewVBox(container.NewHBox(header...))
	for i, r := range v.h.Rows {
		l := widget.NewLabelWithStyle(r, fyne.TextAlignLeading, fyne.TextStyle{Monospace: true})
		l.Truncation = fyne.TextTruncateEllipsis
		row := []fyne.CanvasObject{sized(labelW, heatTileH, l)}
		for _, c := range v.h.Cells[i] {
			row = append(row, sized(heatTileW, heatTileH, v.cellTile(c)))
		}
		grid.Add(container.NewHBox(row...))
	}

	top := container.NewVBox(v.summary, legend())
	if axisNote != "" {
		top.Add(note(axisNote + ". Click a cell to open its record."))
	}
	if len(v.h.Unplaced) > 0 {
		var keys []string
		for _, c := range v.h.Unplaced {
			keys = append(keys, c.Key)
		}
		top.Add(note("Cells outside the grid: " + strings.Join(keys, ", ") + ". They are in the list on the left."))
	}
	v.content = container.NewBorder(container.NewPadded(top), nil, nil, nil, container.NewScroll(container.NewPadded(grid)))
	return v
}

func (v *heatmapView) cellTile(c readout.MatrixCell) fyne.CanvasObject {
	if !c.Present {
		return newOutcomeTile("", "—", lookEmpty, nil)
	}
	return newOutcomeTile("", c.Word, lookOf(c.Outcome), func() { v.open(c) })
}

// open opens a cell's record. A cell's folder is under its parent's; one
// that would leave the record is not followed.
func (v *heatmapView) open(c readout.MatrixCell) {
	if v.onOpen == nil || !c.Present {
		return
	}
	if rel, err := filepath.Rel(v.dir, c.Dir); err == nil && filepath.IsLocal(rel) {
		v.onOpen(c.Dir)
	}
}
