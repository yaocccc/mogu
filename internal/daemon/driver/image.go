package driver

import "encoding/base64"

// ValidImageData validates the encoded data without allocating a second,
// decoded image. Only complete, unpadded groups may precede the last block.
func ValidImageData(data string, encoding *base64.Encoding) bool {
	const block = 4096
	var buf [block / 4 * 3]byte
	for len(data) > block {
		if n, err := encoding.Decode(buf[:], []byte(data[:block])); err != nil || n != len(buf) {
			// Line breaks can cross block boundaries. Let the original decoder
			// validate the entire remainder, including any embedded padding.
			_, err = encoding.DecodeString(data)
			return err == nil
		}
		data = data[block:]
	}
	_, err := encoding.Decode(buf[:], []byte(data))
	return err == nil
}
