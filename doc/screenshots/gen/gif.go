// SPDX-FileCopyrightText: 2026 Philip Eklöf
//
// SPDX-License-Identifier: MIT

package main

import (
	"cmp"
	"image"
	"image/color"
	"image/gif"
	"io"
	"slices"
	"time"
)

type frame struct {
	img  *image.RGBA
	hold time.Duration
}

const gifTick = 10 * time.Millisecond

func encodeLoop(w io.Writer, frames []frame) error {
	pal := loopPalette(frames)
	bounds := frames[0].img.Bounds()
	loop := &gif.GIF{Config: image.Config{ColorModel: pal, Width: bounds.Dx(), Height: bounds.Dy()}}
	// Cache the nearest palette entry for each colour used by the renderer.
	indices := make(map[color.RGBA]uint8)
	for i := 1; i < len(pal); i++ {
		indices[pal[i].(color.RGBA)] = uint8(i)
	}
	var prev *image.Paletted
	for _, f := range frames {
		current := image.NewPaletted(bounds, pal)
		for i := range current.Pix {
			pixel := f.img.Pix[4*i:]
			c := color.RGBA{R: pixel[0], G: pixel[1], B: pixel[2], A: pixel[3]}
			index, ok := indices[c]
			if !ok {
				index = uint8(pal[1:].Index(c) + 1)
				indices[c] = index
			}
			current.Pix[i] = index
		}
		delay := int(f.hold / gifTick)
		delta := current
		if prev != nil {
			delta = changedPixels(prev, current)
		}
		prev = current
		if delta.Rect.Empty() {
			loop.Delay[len(loop.Delay)-1] += delay
			continue
		}
		loop.Image = append(loop.Image, delta)
		loop.Delay = append(loop.Delay, delay)
		loop.Disposal = append(loop.Disposal, gif.DisposalNone)
	}
	return gif.EncodeAll(w, loop)
}

// loopPalette keeps the colours visible for the most time, with index 0
// for transparency.
// One palette for the whole loop keeps text and backgrounds from flickering.
func loopPalette(frames []frame) color.Palette {
	counts := make(map[color.RGBA]int)
	for _, f := range frames {
		weight := int(f.hold / gifTick)
		for pixel := range slices.Chunk(f.img.Pix, 4) {
			counts[color.RGBA{R: pixel[0], G: pixel[1], B: pixel[2], A: pixel[3]}] += weight
		}
	}
	colours := make([]color.RGBA, 0, len(counts))
	for c := range counts {
		colours = append(colours, c)
	}
	slices.SortFunc(colours, func(a, b color.RGBA) int {
		return cmp.Or(cmp.Compare(counts[b], counts[a]),
			cmp.Compare(a.R, b.R), cmp.Compare(a.G, b.G), cmp.Compare(a.B, b.B))
	})
	pal := color.Palette{color.RGBA{}}
	for _, c := range colours[:min(len(colours), 255)] {
		pal = append(pal, c)
	}
	return pal
}

// changedPixels crops a frame to the changes and leaves unchanged pixels
// transparent so the previous frame continues to show through.
func changedPixels(prev, current *image.Paletted) *image.Paletted {
	delta := image.NewPaletted(current.Rect, current.Palette)
	bounds := image.Rectangle{Min: current.Rect.Max, Max: current.Rect.Min}
	for y := current.Rect.Min.Y; y < current.Rect.Max.Y; y++ {
		for x := current.Rect.Min.X; x < current.Rect.Max.X; x++ {
			i := current.PixOffset(x, y)
			if current.Pix[i] == prev.Pix[i] {
				continue
			}
			delta.Pix[i] = current.Pix[i]
			bounds.Min.X = min(bounds.Min.X, x)
			bounds.Min.Y = min(bounds.Min.Y, y)
			bounds.Max.X = max(bounds.Max.X, x+1)
			bounds.Max.Y = max(bounds.Max.Y, y+1)
		}
	}
	return delta.SubImage(bounds).(*image.Paletted)
}
