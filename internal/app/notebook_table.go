package app

import "github.com/zatxm/fego/v26/ui"

const (
	notebookTableColumns = 10
	notebookTableRows    = 8
)

func notebookTableWidth(columns int) int {
	return 48 + 54*columns
}

type notebookTableView struct {
	grid  *ui.Element
	rows  []notebookTableRow
	width float32
	scale float32
	dirty bool
}

type notebookTableRow struct {
	row    *ui.Element
	fields []*ui.Element
	height float32
}

func (c *notebookCanvas) openTablePicker(anchor *ui.Element, at notebookCaret) {
	a := c.host
	if c.formatTarget(at) == nil {
		c.message(a.tr("请先在内容块内选择插入位置"))
		return
	}
	cols, rows := 1, 1
	dimensions := "%d 列 × %d 行"
	title := ui.Text(a.trf(dimensions, cols, rows)).Bold()
	var cells []*ui.Element
	for row := 1; row <= notebookTableRows; row++ {
		for col := 1; col <= notebookTableColumns; col++ {
			cells = append(cells, ui.Box().Fill().Radius(0).Label(a.trf(dimensions, col, row)).OnClick(func() {
				c.closePopup()
				data := make([][]string, row)
				for i := range data {
					data[i] = make([]string, col)
				}
				c.insertAtCaret(at, notebookBlock{Kind: "table", Width: 280, Height: 112, Table: data})
			}))
		}
	}
	paint := ui.Canvas(1, 1, func(p *ui.Painter) {
		b, theme := p.Bounds(), p.Theme()
		cw, rh := b.W/notebookTableColumns, b.H/notebookTableRows
		p.Rect(ui.Rect{W: float32(cols) * cw, H: float32(rows) * rh}, theme.Raised)
		for col := 0; col <= notebookTableColumns; col++ {
			x := min(float32(col)*cw, b.W-1)
			p.Rect(ui.Rect{X: x, W: 1, H: b.H}, theme.InputBorder)
		}
		for row := 0; row <= notebookTableRows; row++ {
			y := min(float32(row)*rh, b.H-1)
			p.Rect(ui.Rect{Y: y, W: b.W, H: 1}, theme.InputBorder)
		}
	}).Fill()
	choices := ui.Grid(notebookTableColumns, cells...).Gap(0).Fill()
	grid := ui.Stack(paint, choices).Grow(1).Fill()
	hover := func(x, y float32) {
		if !tabElementHit(choices, x, y) {
			return
		}
		for i, cell := range cells {
			if !tabElementHit(cell, x, y) {
				continue
			}
			col, row := i%notebookTableColumns+1, i/notebookTableColumns+1
			if cols != col || rows != row {
				cols, rows = col, row
				title.SetText(a.trf(dimensions, cols, rows))
				paint.Refresh()
			}
			return
		}
	}
	card := ui.Card(ui.Column(title, grid).Gap(8).Fill()).Padding(10).Clip()
	c.openPopup(notebookPopup{anchor: anchor, card: card, width: 220, height: 207, pointerMove: hover})
}

func (c *notebookCanvas) tableMinRowHeight() float32 {
	return max(34, 36*c.zoom)
}

func (c *notebookCanvas) tableSurface(w *notebookWidget, block notebookBlock, size float32, parent string, remove func()) *ui.Element {
	a := c.host
	minHeight := c.tableMinRowHeight()
	table := &notebookTableView{rows: make([]notebookTableRow, len(block.Table)), dirty: true}
	w.table = table
	rows := make([]*ui.Element, len(block.Table))
	for row, values := range block.Table {
		fields := make([]*ui.Element, len(values))
		cells := make([]*ui.Element, len(values))
		for col, value := range values {
			field := ui.FitTextArea(value).TextColor(ui.Light.Text).FontSize(size).Fill().
				Label(a.trf("单元格 %d，%d", row+1, col+1))
			field.OnChange(func(value string) {
				if b := c.block(block.ID); b != nil && b.Table[row][col] != value {
					b.Table[row][col] = value
					table.dirty = true
					c.changed()
				}
			})
			fields[col] = field
			cells[col] = noteInlineInput(field, nil, ui.Light.Background).Radius(0).Grow(1).Clip()
		}
		line := ui.Row(cells...).Gap(0).FillWidth().Height(minHeight)
		table.rows[row] = notebookTableRow{row: line, fields: fields, height: minHeight}
		rows[row] = line
	}
	layout := ui.Column(rows...).Gap(0).Fill()
	// Fractional device pixels can close the gaps between adjacent cells.
	lines := ui.Canvas(1, 1, func(p *ui.Painter) {
		r, origin, ink := p.Bounds(), layout.Bounds(), ui.Light.InputBorder
		for _, cell := range table.rows[0].fields {
			p.Rect(ui.Rect{X: cell.Bounds().X - origin.X, W: 1, H: r.H}, ink)
		}
		for _, row := range table.rows {
			p.Rect(ui.Rect{Y: row.row.Bounds().Y - origin.Y, W: r.W, H: 1}, ink)
		}
		p.Rect(ui.Rect{X: r.W - 1, W: 1, H: r.H}, ink)
		p.Rect(ui.Rect{Y: r.H - 1, W: r.W, H: 1}, ink)
	}).Fill()
	table.grid = ui.Stack(layout, lines).Grow(1).Fill()
	var more *ui.Element
	more = sizedIconButton("more", a.tr("更多"), 12, func() {
		items := []ui.MenuItem{{Label: a.tr("删除"), Action: remove}}
		c.openMenu(more, c.blockLineMenu(parent, block.ID, items))
	}, &ui.Light).Size(22, 22)
	return ui.Row(table.grid, more).Gap(notebookItemGap).Padding(0, 5, 0, 0).AlignItems(ui.Start).Fill()
}

func (c *notebookCanvas) fitTable(w *notebookWidget) bool {
	t := w.table
	width := t.grid.Bounds().W
	scale := c.scale()
	if width <= 0 || width == t.width && scale == t.scale && !t.dirty {
		return false
	}
	t.width, t.scale, t.dirty = width, scale, false
	var height float32
	for i := range t.rows {
		row := &t.rows[i]
		h := c.tableMinRowHeight()
		for _, field := range row.fields {
			h = max(h, field.WrappedContentHeight())
		}
		if h != row.height {
			row.row.Height(h)
			row.height = h
		}
		height += h
	}
	height /= c.zoom
	if c.textHeights[w.id] == height {
		return false
	}
	if c.textHeights == nil {
		c.textHeights = make(map[string]float32)
	}
	c.textHeights[w.id] = height
	return true
}

func (c *notebookCanvas) tableContainsFocus() bool {
	for w := range c.visibleWidgets {
		if w.table != nil && w.table.grid.ContainsFocus() {
			return true
		}
	}
	return false
}
