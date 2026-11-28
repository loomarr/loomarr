package media

import "testing"

// Admission prices a session by its source's class, so a boundary that moves changes how many
// channels a host admits.
func TestClassOf(t *testing.T) {
	for name, tc := range map[string]struct {
		format MediaFormat
		want   StreamClass
	}{
		"no stream facts":  {MediaFormat{}, ClassSDR},
		"1080p 8-bit":      {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p"}, ClassSDR},
		"1080p 10-bit":     {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p10le"}, ClassHEVC10},
		"taller than 1080": {MediaFormat{Width: 1920, Height: 1081, PixelFormat: "yuv420p"}, ClassHDR4K},
		"wider than 1920":  {MediaFormat{Width: 1921, Height: 800, PixelFormat: "yuv420p"}, ClassHDR4K},
		"4K 10-bit SDR":    {MediaFormat{Width: 3840, Height: 2160, PixelFormat: "yuv420p10le"}, ClassHDR4K},
		"1080p PQ":         {MediaFormat{Width: 1920, Height: 1080, ColorTransfer: "smpte2084"}, ClassHDR4K},
		"720p HLG":         {MediaFormat{Width: 1280, Height: 720, ColorTransfer: "arib-std-b67"}, ClassHDR4K},
	} {
		if got := ClassOf(tc.format); got != tc.want {
			t.Errorf("%s: ClassOf = %q, want %q", name, got, tc.want)
		}
	}
}

func TestIsTenBit(t *testing.T) {
	for pixfmt, want := range map[string]bool{
		"yuv420p10le": true,
		"yuv422p10be": true,
		"p010le":      true,
		"yuv420p":     false,
		"nv12":        false,
		"10le":        false, // a bare suffix names no format
		"":            false,
	} {
		if got := isTenBit(pixfmt); got != want {
			t.Errorf("isTenBit(%q) = %v, want %v", pixfmt, got, want)
		}
	}
}
