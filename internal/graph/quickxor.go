package graph

import (
	"encoding/base64"
	"encoding/binary"
)

const (
	quickXorBits  = 160
	quickXorShift = 11
)

// QuickXor computes a quickXorHash, the fingerprint that OneDrive gives of
// every file. It finds damaged content, but it is no protection against someone
// who changes it on purpose. The zero value is ready to use.
//
// It is an io.Writer, so io.MultiWriter or io.Copy can feed it.
//
// Imagine a ring of 160 bits. Each byte is XORed into it 11 bits further than
// the byte before. At the end, so is the length.
//
// https://learn.microsoft.com/en-us/onedrive/developer/code-snippets/quickxorhash
type QuickXor struct {
	ring   [quickXorBits / 8]byte
	pos    int // the bit in ring where the next byte goes
	length uint64
}

// Write adds p to the content. It never fails.
func (q *QuickXor) Write(p []byte) (int, error) {
	pos := q.pos
	for _, b := range p {
		// Unless pos is a multiple of 8, the byte is spread over two of ring.
		i, shift := pos/8, pos%8
		wide := uint16(b) << shift
		q.ring[i] ^= byte(wide)
		if i++; i == len(q.ring) {
			i = 0
		}
		q.ring[i] ^= byte(wide >> 8)

		if pos += quickXorShift; pos >= quickXorBits {
			pos -= quickXorBits
		}
	}
	q.pos = pos
	q.length += uint64(len(p))
	return len(p), nil
}

// Sum returns the hash of what was written so far, in base64 as Graph sends it.
func (q *QuickXor) Sum() string {
	sum := q.ring // an array, so this is a copy
	end := sum[len(sum)-8:]
	binary.LittleEndian.PutUint64(end, binary.LittleEndian.Uint64(end)^q.length)
	return base64.StdEncoding.EncodeToString(sum[:])
}
