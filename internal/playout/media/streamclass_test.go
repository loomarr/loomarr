package media

import "testing"

// Admission prices a session by its source's class, so a misclassified source is admitted at the
// wrong cost.
func TestClassOf(t *testing.T) {
	for name, tc := range map[string]struct {
		format MediaFormat
		want   StreamClass
	}{
		"no stream facts":       {MediaFormat{}, ClassSDR},
		"8-bit 1080p":           {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p"}, ClassSDR},
		"10-bit 1080p":          {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p10le"}, ClassHEVC10},
		"10-bit big-endian":     {MediaFormat{Width: 1280, Height: 720, PixelFormat: "yuv420p10be"}, ClassHEVC10},
		"8-bit taller than HD":  {MediaFormat{Width: 1920, Height: 1081, PixelFormat: "yuv420p"}, ClassHDR4K},
		"8-bit wider than HD":   {MediaFormat{Width: 1921, Height: 800, PixelFormat: "yuv420p"}, ClassHDR4K},
		"8-bit 4K":              {MediaFormat{Width: 3840, Height: 2160, PixelFormat: "yuv420p"}, ClassHDR4K},
		"PQ HDR at 1080p":       {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p10le", ColorTransfer: "smpte2084"}, ClassHDR4K},
		"HLG HDR, upper-cased":  {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p10le", ColorTransfer: "ARIB-STD-B67"}, ClassHDR4K},
		"SDR transfer at 10bit": {MediaFormat{Width: 1920, Height: 1080, PixelFormat: "yuv420p10le", ColorTransfer: "bt709"}, ClassHEVC10},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ClassOf(tc.format); got != tc.want {
				t.Errorf("ClassOf(%+v) = %q, want %q", tc.format, got, tc.want)
			}
		})
	}
}

func TestIsTenBit(t *testing.T) {
	for pixfmt, want := range map[string]bool{
		"":            false,
		"10le":        false, // the suffix alone names no pixel format
		"yuv420p":     false,
		"yuv420p10le": true,
		"yuv420p10be": true,
		"p010le":      true,
		"yuv420p12le": false,
		"yuv420p10":   false,
		"gray10le":    true,
	} {
		if got := isTenBit(pixfmt); got != want {
			t.Errorf("isTenBit(%q) = %v, want %v", pixfmt, got, want)
		}
	}
}
