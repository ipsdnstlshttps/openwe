package tray

import (
	"image"
	"image/color"
	"image/draw"
	"strconv"
)

func puffIcon(sprite, palette []string) *image.NRGBA {
	icon := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y, row := range sprite {
		for x, pixel := range row {
			if pixel == '.' {
				continue
			}
			rgb, _ := strconv.ParseUint(palette[pixel-'0'][1:], 16, 24)
			color := color.NRGBA{R: byte(rgb >> 16), G: byte(rgb >> 8), B: byte(rgb), A: 255}
			rect := image.Rect(1+2*x, 2+2*y, 3+2*x, 4+2*y)
			draw.Draw(icon, rect, image.NewUniform(color), image.Point{}, draw.Src)
		}
	}
	return icon
}
