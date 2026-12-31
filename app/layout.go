package main

// Window size is measured in physical pixels on a per-monitor DPI-aware
// process; preserve the intended logical size without exceeding the display.
func desktopSize(dpi, sw, sh uint) (uint, uint) {
	if dpi < 96 || dpi > 480 {
		dpi = 96
	}
	w, h := 1160*dpi/96, 800*dpi/96
	if sw > 0 && w > sw*94/100 {
		w = sw * 94 / 100
	}
	if sh > 0 && h > sh*90/100 {
		h = sh * 90 / 100
	}
	return w, h
}
