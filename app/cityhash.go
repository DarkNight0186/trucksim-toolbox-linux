package main

import (
	"encoding/binary"
	"math/bits"
)

// CityHash64 version 1.0, which HashFS archives use for their paths. After Google's CityHash (MIT, see THIRD-PARTY.txt).

const (
	city0 = 0xc3a5c85c97cb3127
	city1 = 0xb492b66fbe98f273
	city2 = 0x9ae16a3b2f90404f
	city3 = 0xc949d7c7509e6557
)

func rotr(v uint64, n int) uint64 { return bits.RotateLeft64(v, -n) }
func mix(v uint64) uint64         { return v ^ v>>47 }
func u64(s []byte, at int) uint64 { return binary.LittleEndian.Uint64(s[at:]) }
func u32(s []byte, at int) uint64 { return uint64(binary.LittleEndian.Uint32(s[at:])) }
func hash16(u, v uint64) uint64 {
	const mul = 0x9ddfea08eb382d69
	a := mix((u ^ v) * mul)
	return mix((v^a)*mul) * mul
}

func weak32(s []byte, a, b uint64) (uint64, uint64) {
	w, x, y, z := u64(s, 0), u64(s, 8), u64(s, 16), u64(s, 24)
	a += w
	b = rotr(b+a+z, 21)
	c := a
	a += x + y
	b += rotr(a, 44)
	return a + z, b + c
}

func cityHash64(s []byte) uint64 {
	n := len(s)
	l := uint64(n)
	switch {
	case n == 0:
		return city2
	case n < 4:
		y := uint64(s[0]) + uint64(s[n>>1])<<8
		z := l + uint64(s[n-1])<<2
		return mix(uint64(uint32(y))*city2^uint64(uint32(z))*city3) * city2
	case n <= 8:
		return hash16(l+u32(s, 0)<<3, u32(s, n-4))
	case n <= 16:
		a, b := u64(s, 0), u64(s, n-8)
		return hash16(a, rotr(b+l, n)) ^ b
	case n <= 32:
		a, b, c, d := u64(s, 0)*city1, u64(s, 8), u64(s, n-8)*city2, u64(s, n-16)*city0
		return hash16(rotr(a-b, 43)+rotr(c, 30)+d, a+rotr(b^city3, 20)-c+l)
	case n <= 64:
		z := u64(s, 24)
		a := u64(s, 0) + (l+u64(s, n-16))*city0
		b, c := rotr(a+z, 52), rotr(a, 37)
		a += u64(s, 8)
		c += rotr(a, 7)
		a += u64(s, 16)
		vf, vs := a+z, b+rotr(a, 31)+c
		a = u64(s, 16) + u64(s, n-32)
		z = u64(s, n-8)
		b, c = rotr(a+z, 52), rotr(a, 37)
		a += u64(s, n-24)
		c += rotr(a, 7)
		a += u64(s, n-16)
		wf, ws := a+z, b+rotr(a, 31)+c
		return mix(mix((vf+ws)*city2+(wf+vs)*city0)*city0+vs) * city2
	}
	x := u64(s, n-40)
	y := u64(s, n-16) + u64(s, n-56)
	z := hash16(u64(s, n-48)+l, u64(s, n-24))
	v0, v1 := weak32(s[n-64:], l, z)
	w0, w1 := weak32(s[n-32:], y+city1, x)
	x = x*city1 + u64(s, 0)
	for left := (n - 1) &^ 63; left != 0; left -= 64 {
		x = rotr(x+y+v0+u64(s, 8), 37) * city1
		y = rotr(y+v1+u64(s, 48), 42) * city1
		x ^= w1
		y += v0 + u64(s, 40)
		z = rotr(z+w0, 33) * city1
		v0, v1 = weak32(s, v1*city1, x+w0)
		w0, w1 = weak32(s[32:], z+w1, y+u64(s, 16))
		z, x = x, z
		s = s[64:]
	}
	return hash16(hash16(v0, w0)+mix(y)*city1+z, hash16(v1, w1)+x)
}
