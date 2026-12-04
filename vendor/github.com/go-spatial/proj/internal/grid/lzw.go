// Copyright (C) 2026, the go-spatial/proj contributors
//
// Portions of this code were derived from the PROJ.4 software
// In keeping with the terms of the PROJ.4 project, this software
// is provided under the MIT-style license in `LICENSE.md` and may
// additionally be subject to the copyrights of the PROJ.4 authors.

package grid

import "errors"

// lzwDecode decodes TIFF's LZW: codes most significant bit first, 9 to 12
// bits wide, Clear 256, EndOfInformation 257, and the code width growing
// one code early, as libtiff writes it.
func lzwDecode(src []byte, want int) ([]byte, error) {
	const clear, eoi = 256, 257
	var prefix [4096]uint16
	var suffix [4096]byte
	var first [4096]byte
	var length [4096]uint16
	for i := 0; i < 256; i++ {
		suffix[i], first[i], length[i] = byte(i), byte(i), 1
	}
	out := make([]byte, 0, want)
	width, next, prev := 9, 258, -1
	var acc uint32
	nbits := 0
	pos := 0
	emit := func(code int) {
		n := int(length[code])
		start := len(out)
		for k := 0; k < n; k++ {
			out = append(out, 0)
		}
		for i := start + n - 1; i >= start; i-- {
			out[i] = suffix[code]
			code = int(prefix[code])
		}
	}
	for {
		for nbits < width {
			if pos >= len(src) {
				return out, nil // no EndOfInformation: take what there is
			}
			acc = acc<<8 | uint32(src[pos])
			pos++
			nbits += 8
		}
		code := int(acc>>uint(nbits-width)) & (1<<uint(width) - 1)
		nbits -= width
		switch {
		case code == eoi:
			return out, nil
		case code == clear:
			width, next, prev = 9, 258, -1
			continue
		case prev < 0:
			if code > 255 {
				return nil, errors.New("lzw: bad first code")
			}
			emit(code)
			prev = code
			continue
		}
		var f byte
		switch {
		case code < next:
			f = first[code]
			emit(code)
		case code == next:
			f = first[prev]
			emit(prev)
			out = append(out, f)
		default:
			return nil, errors.New("lzw: bad code")
		}
		if next < 4096 {
			prefix[next] = uint16(prev)
			suffix[next] = f
			first[next] = first[prev]
			length[next] = length[prev] + 1
			next++
		}
		if next >= 1<<uint(width)-1 && width < 12 {
			width++
		}
		prev = code
		if len(out) >= want {
			return out, nil
		}
	}
}
