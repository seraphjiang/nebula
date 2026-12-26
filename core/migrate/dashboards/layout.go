package dashboards

// Fit clamps a panel into the 12 column grid with the dashboards extension's minimum size.
func Fit(p Panel) Panel {
	if p.W < 2 {
		p.W = 2
	}
	if p.W > Cols {
		p.W = Cols
	}
	if p.H < 2 {
		p.H = 2
	}
	if p.X < 0 {
		p.X = 0
	}
	if p.X+p.W > Cols {
		p.X = Cols - p.W
	}
	if p.Y < 0 {
		p.Y = 0
	}
	return p
}

// Scale converts a source grid position to Nebula cells: colDiv source columns per Nebula column, rowDiv source
// rows per Nebula row.
func Scale(x, y, w, h int, colDiv, rowDiv float64) (int, int, int, int) {
	c := func(v, d float64) int { return int(v/d + 0.5) }
	nx, nw := c(float64(x), colDiv), c(float64(w), colDiv)
	if nw < 1 {
		nw = 1
	}
	ny, nh := c(float64(y), rowDiv), c(float64(h), rowDiv)
	if nh < 2 {
		nh = 2
	}
	return nx, ny, nw, nh
}

// FlowLayout places panels without source positions left to right, rows of perRow panels.
func FlowLayout(index, perRow int) (x, y, w, h int) {
	if perRow < 1 {
		perRow = 2
	}
	w = Cols / perRow
	return (index % perRow) * w, (index / perRow) * 4, w, 4
}
