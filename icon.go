package main

import (
	"encoding/binary"
	"math"
)

// makeIconBits builds a 32x32 icon image (BITMAPINFOHEADER + BGRA pixels +
// AND mask) suitable for CreateIconFromResourceEx. It draws a black disc with
// a coloured ring and three signal bars.
func makeIconBits(r, g, b byte) []byte {
	const n = 32
	hdr := make([]byte, 40)
	binary.LittleEndian.PutUint32(hdr[0:], 40)
	binary.LittleEndian.PutUint32(hdr[4:], n)
	binary.LittleEndian.PutUint32(hdr[8:], n*2) // XOR + AND
	binary.LittleEndian.PutUint16(hdr[12:], 1)
	binary.LittleEndian.PutUint16(hdr[14:], 32)
	px := make([]byte, n*n*4)
	bars := [][3]int{{9, 12, 6}, {14, 17, 10}, {19, 22, 14}} // x0, x1, height
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			dx, dy := float64(x)-15.5, float64(y)-15.5
			d := math.Sqrt(dx*dx + dy*dy)
			a := math.Max(0, math.Min(1, 15.8-d))
			cr, cg, cb := byte(12), byte(12), byte(12)
			if d > 12.2 && d <= 15 {
				cr, cg, cb = r, g, b
			}
			if y <= 23 && y > 23-17 {
				for _, br := range bars {
					if x >= br[0] && x <= br[1] && y > 23-br[2] {
						cr, cg, cb = r, g, b
					}
				}
			}
			row := n - 1 - y // bottom-up
			o := (row*n + x) * 4
			px[o], px[o+1], px[o+2], px[o+3] = cb, cg, cr, byte(a*255)
		}
	}
	mask := make([]byte, n*4) // all zero: alpha channel drives transparency
	out := append(hdr, px...)
	return append(out, mask...)
}
