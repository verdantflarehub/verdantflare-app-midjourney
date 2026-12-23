package mjclient

import (
	"bytes"
	"context"
	"fmt"
	"github.com/ehmo/mj/internal/mjapi"
	"image"
	"image/color"
	"image/draw"
	"strings"
)

// MaskCanvas interprets nonzero RGB mask pixels as editable, independently of
// alpha (an opaque black mask is still an empty mask). It never resizes inputs.
func MaskCanvas(sourceBytes, maskBytes []byte) (*image.NRGBA, error) {
	src, err := decodeBounded(sourceBytes)
	if err != nil {
		return nil, err
	}
	mask, err := decodeBounded(maskBytes)
	if err != nil {
		return nil, err
	}
	b, m := src.Bounds(), mask.Bounds()
	if b.Size() != m.Size() {
		return nil, fmt.Errorf("mask dimensions must match source")
	}
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			p := color.NRGBAModel.Convert(mask.At(m.Min.X+x, m.Min.Y+y)).(color.NRGBA)
			if p.R != 0 || p.G != 0 || p.B != 0 {
				out.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
	return out, nil
}

func decodeBounded(data []byte) (image.Image, error) {
	if len(data) == 0 || len(data) > 20<<20 {
		return nil, fmt.Errorf("image exceeds byte limit")
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64*1024*1024 {
		return nil, fmt.Errorf("invalid image dimensions or format")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// SelectionPNG rejects ambiguous masks and transparent pixels outside the selection.
func SelectionPNG(source, mask []byte) (*image.NRGBA, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(mask))
	if err != nil || format != "png" || cfg.ColorModel != color.GrayModel {
		return nil, fmt.Errorf("expected 8-bit grayscale PNG mask")
	}
	canvas, err := MaskCanvas(source, mask)
	if err != nil {
		return nil, err
	}
	m, err := decodeBounded(mask)
	if err != nil {
		return nil, err
	}
	gray, ok := m.(*image.Gray)
	if !ok {
		return nil, fmt.Errorf("invalid selection")
	}
	selected := 0
	for i, v := range gray.Pix {
		switch v {
		case 255:
			selected++
		case 0:
			if canvas.Pix[4*i+3] != 255 {
				return nil, fmt.Errorf("transparent protected region")
			}
		default:
			return nil, fmt.Errorf("nonbinary selection")
		}
	}
	if selected == 0 || selected == len(gray.Pix) {
		return nil, fmt.Errorf("empty or full selection")
	}
	return canvas, nil
}

func (c *Client) VaryMask(ctx context.Context, sourceBytes, maskBytes []byte, prompt string, mode mjapi.Mode) (mjapi.Job, error) {
	canvas, err := MaskCanvas(sourceBytes, maskBytes)
	if err != nil {
		return mjapi.Job{}, err
	}
	return c.submitCanvas(ctx, canvas, prompt, mode)
}

func (c *Client) RetextureBytes(ctx context.Context, sourceBytes []byte, prompt, ar string, mode mjapi.Mode) (mjapi.Job, error) {
	if _, err := decodeBounded(sourceBytes); err != nil {
		return mjapi.Job{}, err
	}
	url, err := c.UploadBytes(ctx, sourceBytes, "source.png")
	if err != nil {
		return mjapi.Job{}, err
	}
	parts := []string{strings.TrimSpace(prompt)}
	if ar != "" {
		parts = append(parts, "--ar", ar)
	}
	parts = append(parts, "--dref", url, "--v", "7")
	return c.submitOne(ctx, mode, false, "retexture", map[string]any{"prompt": strings.Join(parts, " ")})
}
