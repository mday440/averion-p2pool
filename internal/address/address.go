// Package address validates Monero wallet addresses.
//
// P2Pool pays out to a primary (standard) address only, so on mainnet the
// address must start with "4". Subaddresses ("8...") and integrated addresses
// are rejected with a clear message.
package address

import (
	"bytes"
	"errors"
	"fmt"
	"math/bits"
	"strings"
)

const alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// Network tags (varint prefixes) for mainnet.
const (
	tagMainnetStandard   = 18
	tagMainnetIntegrated = 19
	tagMainnetSubaddress = 42
)

var encodedBlockSizes = []int{0, 2, 3, 5, 6, 7, 9, 10, 11} // index = decoded bytes

// Validate returns nil if addr is a valid Monero mainnet primary address.
func Validate(addr string) error {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errors.New("enter your Monero wallet address")
	}
	raw, err := decodeBase58(addr)
	if err != nil {
		return fmt.Errorf("not a Monero address: %w", err)
	}
	if len(raw) < 5 {
		return errors.New("address is too short")
	}
	body, sum := raw[:len(raw)-4], raw[len(raw)-4:]
	if h := Keccak256(body); !bytes.Equal(h[:4], sum) {
		return errors.New("checksum does not match; check for a typo")
	}
	switch body[0] {
	case tagMainnetStandard:
		if len(body) != 65 {
			return errors.New("unexpected address length")
		}
		return nil
	case tagMainnetSubaddress:
		return errors.New("this is a subaddress; P2Pool needs your wallet's primary address (starts with 4)")
	case tagMainnetIntegrated:
		return errors.New("this is an integrated address; P2Pool needs your wallet's primary address (starts with 4)")
	default:
		return errors.New("not a Monero mainnet address")
	}
}

func decodeBase58(s string) ([]byte, error) {
	var out []byte
	for len(s) > 0 {
		n := 11
		if len(s) < 11 {
			n = len(s)
		}
		block, err := decodeBlock(s[:n])
		if err != nil {
			return nil, err
		}
		out = append(out, block...)
		s = s[n:]
	}
	return out, nil
}

func decodeBlock(s string) ([]byte, error) {
	size := -1
	for i, n := range encodedBlockSizes {
		if n == len(s) {
			size = i
		}
	}
	if size <= 0 {
		return nil, errors.New("invalid length")
	}
	var num uint64
	for _, c := range s {
		d := strings.IndexRune(alphabet, c)
		if d < 0 {
			return nil, fmt.Errorf("invalid character %q", c)
		}
		hi, lo := bits.Mul64(num, 58)
		if hi != 0 {
			return nil, errors.New("overflow")
		}
		var carry uint64
		num, carry = bits.Add64(lo, uint64(d), 0)
		if carry != 0 {
			return nil, errors.New("overflow")
		}
	}
	if size < 8 && num>>(8*uint(size)) != 0 {
		return nil, errors.New("overflow")
	}
	b := make([]byte, size)
	for i := size - 1; i >= 0; i-- {
		b[i] = byte(num)
		num >>= 8
	}
	return b, nil
}
