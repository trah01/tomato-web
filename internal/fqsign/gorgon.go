package fqsign

import (
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"time"
)

// Gorgon 生成 x-gorgon（8404 方案），用于设备激活与 registerkey 签名。
func Gorgon(query string, ts int64) string {
	if ts <= 0 {
		ts = time.Now().Unix()
	}
	var rnd [2]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		rnd = [2]byte{0x12, 0x34}
	}
	return gorgonWithRand(query, ts, rnd)
}

func gorgonWithRand(query string, ts int64, rnd [2]byte) string {
	sum := md5.Sum([]byte(query)) // pi-lens-ignore: go-weak-hash -- 上游 x-gorgon 协议固定使用 MD5
	t := uint32(ts)

	data := make([]byte, 16)
	copy(data[0:4], sum[0:4])
	data[9] = 1
	data[10] = 7
	data[11] = 4
	data[12] = byte(t >> 24)
	data[13] = byte(t >> 16)
	data[14] = byte(t >> 8)
	data[15] = byte(t)

	table := make([]int64, 256)
	for i := range table {
		table[i] = int64(i)
	}
	key := [8]int64{74, 0, 22, int64(rnd[1]), 71, 108, 0, int64(rnd[0])}
	var j int64
	for i := 0; i < 256; i++ {
		j = (j + table[i] + key[i&7]) & 0xFFFF_FFFF
		j &= 255
		table[i] = table[j]
	}

	dlen := len(data)
	var k int64
	for i := 1; i <= dlen; i++ {
		idx := ((((int64(i) - 1) ^ 1) + ((int64(i) - 1) & 1)) << 1) & 255
		tableVal := table[idx]
		xorVal := k ^ tableVal
		k = (((k | tableVal) << 1) - xorVal) & 0xFFFF_FFFF

		idx2 := k & 255
		tableVal2 := table[idx2]
		table[idx] = tableVal2
		table[idx2] = tableVal2

		encIdx := (tableVal2 + tableVal2) & 255
		data[i-1] = byte(int64(data[i-1]) ^ table[encIdx])
	}

	const (
		w2 int64 = 0xFFFF_FFAA
		w3 int64 = 85
		w4 int64 = 51
	)
	lenInv := (^int64(dlen)) & 0xFFFF_FFFF

	for i := 1; i <= dlen; i++ {
		val := int64(data[i-1])
		val = ((val >> 4) & 15) | ((val & 15) << 4)
		data[i-1] = byte(val & 255)

		if i == dlen {
			data[i-1] = byte(val ^ int64(data[0]))
		} else {
			next := int64(data[i])
			data[i-1] = byte((val | next) - (val & next))
		}

		val = int64(data[i-1])
		val = (w2 & (val << 1)) | (w3 & (val >> 1))
		mix := ((val << 2) & 0xFFFF_FFCF) | (w4 & (val >> 2))

		high := (mix >> 4) & 15
		low := mix & 268_435_455
		mix = (low << 4) | high

		data[i-1] = byte((mix ^ lenInv) & 255)
	}

	out := make([]byte, 0, 6+len(data))
	out = append(out, 132, 4, rnd[0], rnd[1], 0, 0)
	out = append(out, data...)
	return hex.EncodeToString(out)
}
