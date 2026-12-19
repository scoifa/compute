package work

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
)

const (
	Kind          = "mandelbrot-v1"
	MaxWidth      = 1024
	MaxHeight     = 1024
	MaxIterations = 4096
	MaxTasks      = 64
	TaskMemoryMiB = 32
)

type Spec struct {
	Kind       string `json:"kind"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Iterations int    `json:"iterations"`
	Rows       int    `json:"rows"`
}

func (s Spec) Validate() error {
	if s.Kind != Kind || s.Width < 16 || s.Width > MaxWidth || s.Height < 16 || s.Height > MaxHeight ||
		s.Iterations < 1 || s.Iterations > MaxIterations || s.Rows < 1 || s.Rows > 64 || (s.Height+s.Rows-1)/s.Rows > MaxTasks {
		return fmt.Errorf("invalid workload: require %s, dimensions 16–1024, iterations 1–4096, rows 1–64 and at most 64 tiles", Kind)
	}
	return nil
}

type Tile struct {
	Spec  Spec `json:"spec"`
	Start int  `json:"start"`
	End   int  `json:"end"`
}

func (t Tile) Validate() error {
	if err := t.Spec.Validate(); err != nil {
		return err
	}
	if t.Start < 0 || t.Start >= t.Spec.Height || t.Start%t.Spec.Rows != 0 ||
		t.End != min(t.Start+t.Spec.Rows, t.Spec.Height) {
		return fmt.Errorf("invalid tile bounds")
	}
	return nil
}

func Render(ctx context.Context, t Tile) ([]byte, error) {
	if err := t.Validate(); err != nil {
		return nil, err
	}
	// Fixed-point coordinates and iteration make the pixel values independent
	// of floating-point fusion differences across supported architectures.
	const scale int64 = 1 << 24
	pixels := make([]byte, t.Spec.Width*(t.End-t.Start))
	for y := t.Start; y < t.End; y++ {
		ci := -5*scale/4 + int64(y)*5*scale/(2*int64(t.Spec.Height))
		for x := 0; x < t.Spec.Width; x++ {
			// Cancellation is checked per pixel. Each pixel has a fixed iteration cap.
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			cr := -21*scale/10 + int64(x)*31*scale/(10*int64(t.Spec.Width))
			var zr, zi int64
			n := 0
			for n < t.Spec.Iterations {
				zr2, zi2 := zr*zr, zi*zi
				if zr2+zi2 > 4*scale*scale {
					break
				}
				zr, zi = (zr2-zi2)/scale+cr, 2*zr*zi/scale+ci
				n++
			}
			if n < t.Spec.Iterations {
				pixels[(y-t.Start)*t.Spec.Width+x] = byte(255 * n / t.Spec.Iterations)
			}
		}
	}
	return pixels, nil
}

func PNG(dst io.Writer, s Spec, pixels []byte) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if len(pixels) != s.Width*s.Height {
		return fmt.Errorf("invalid assembled pixel count")
	}
	img := &image.Gray{Pix: pixels, Stride: s.Width, Rect: image.Rect(0, 0, s.Width, s.Height)}
	return png.Encode(dst, img)
}
