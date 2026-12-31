package main

import "testing"

func TestDesktopSize(t *testing.T) {
	for _, v := range []struct{ dpi, w, h, wantW, wantH uint }{{96, 1920, 1080, 1160, 800}, {144, 2560, 1440, 1740, 1200}, {192, 1920, 1080, 1804, 972}, {0, 1920, 1080, 1160, 800}} {
		w, h := desktopSize(v.dpi, v.w, v.h)
		if w != v.wantW || h != v.wantH {
			t.Fatalf("%+v got %d x %d", v, w, h)
		}
	}
}
