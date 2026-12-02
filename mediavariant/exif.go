package mediavariant

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"io"
)

// jpegOrientation returns the EXIF orientation (1..8) of a JPEG, or 1 when the
// file has none or the metadata is malformed. Only the APP1/Exif segment before
// the start-of-scan is read; every offset is bounds-checked.
func jpegOrientation(b []byte) int {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return 1
	}
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			return 1
		}
		marker := b[i+1]
		if marker == 0xFF { // fill byte
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 { // SOS / EOI: metadata is over
			return 1
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) { // standalone markers
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(b) {
			return 1
		}
		if marker == 0xE1 && segLen >= 8 && string(b[i+4:i+10]) == "Exif\x00\x00" {
			return tiffOrientation(b[i+10 : i+2+segLen])
		}
		i += 2 + segLen
	}
	return 1
}

func tiffOrientation(t []byte) int {
	if len(t) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(t[2:4]) != 42 {
		return 1
	}
	off := int(bo.Uint32(t[4:8]))
	if off < 8 || off+2 > len(t) {
		return 1
	}
	n := int(bo.Uint16(t[off : off+2]))
	for k := 0; k < n; k++ {
		e := off + 2 + k*12
		if e+12 > len(t) {
			return 1
		}
		if bo.Uint16(t[e:e+2]) == 0x0112 {
			if bo.Uint16(t[e+2:e+4]) != 3 { // SHORT
				return 1
			}
			v := int(bo.Uint16(t[e+8 : e+10]))
			if v >= 1 && v <= 8 {
				return v
			}
			return 1
		}
	}
	return 1
}

// hasForeignICC reports whether the image embeds an ICC profile that is not
// sRGB (a Display P3 or Adobe RGB photo). Re-encoding drops the profile and the
// scaler works on gamma-encoded values, so such images would come out
// desaturated: Transform returns the original for them instead. Detection is by
// the "sRGB" text every sRGB profile carries in its description (JPEG APP2
// ICC_PROFILE, PNG iCCP; a PNG sRGB chunk counts as sRGB). Malformed metadata
// reads as "no profile".
func hasForeignICC(data []byte, k kind) bool {
	switch k {
	case kindJPEG:
		return jpegICCForeign(data)
	case kindPNG:
		return pngICCForeign(data)
	}
	return false
}

func jpegICCForeign(b []byte) bool {
	if len(b) < 4 || b[0] != 0xFF || b[1] != 0xD8 {
		return false
	}
	var profile []byte
	i := 2
	for i+4 <= len(b) {
		if b[i] != 0xFF {
			break
		}
		marker := b[i+1]
		if marker == 0xFF {
			i++
			continue
		}
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			i += 2
			continue
		}
		segLen := int(binary.BigEndian.Uint16(b[i+2 : i+4]))
		if segLen < 2 || i+2+segLen > len(b) {
			break
		}
		if marker == 0xE2 && segLen >= 16 && string(b[i+4:i+16]) == "ICC_PROFILE\x00" {
			profile = append(profile, b[i+18:i+2+segLen]...)
			if len(profile) > 1<<20 {
				break
			}
		}
		i += 2 + segLen
	}
	return len(profile) > 0 && !bytes.Contains(profile, []byte("sRGB"))
}

func pngICCForeign(b []byte) bool {
	i := 8
	for i+12 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[i : i+4]))
		typ := string(b[i+4 : i+8])
		if n < 0 || i+12+n > len(b) {
			return false
		}
		switch typ {
		case "sRGB":
			return false
		case "IDAT":
			return false
		case "iCCP":
			d := b[i+8 : i+8+n]
			z := bytes.IndexByte(d, 0)
			if z < 0 || z+2 > len(d) {
				return false
			}
			zr, err := zlib.NewReader(bytes.NewReader(d[z+2:]))
			if err != nil {
				return false
			}
			prof, _ := io.ReadAll(io.LimitReader(zr, 1<<20))
			return len(prof) > 0 && !bytes.Contains(prof, []byte("sRGB"))
		}
		i += 12 + n
	}
	return false
}
