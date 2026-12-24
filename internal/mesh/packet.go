// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package mesh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
)

const (
	// 包类型：data 承载加密 IP 包，register 用于向中继登记 UDP 地址，unreach 是中继回的不可达提示。
	KindData     byte = 1
	KindRegister byte = 2
	KindUnreach  byte = 3

	packetMagic   = "MTN1"
	packetVersion = 1
	maxNodeIDLen  = 96
	// MaxPacket 是单个 UDP 封包的最大长度（虚拟网卡 MTU 1280 + 头部余量）。
	MaxPacket = 1600
	// unreachPayload 是中继不可达提示携带的目标节点 ID 长度上限。
	maxUnreachPayload = maxNodeIDLen
)

var errBadPacket = errors.New("组网封包格式错误")

// Datagram 是 UDP 上的封包。头部明文只含节点 ID（中继据此查表），
// IP 包本身用节点间共享密钥做 AES-256-GCM 加密。
type Datagram struct {
	Kind    byte
	Src     string
	Dst     string
	Nonce   []byte
	Payload []byte
}

func (d Datagram) Encode() ([]byte, error) {
	if len(d.Src) > maxNodeIDLen || len(d.Dst) > maxNodeIDLen {
		return nil, errors.New("节点 ID 过长")
	}
	if d.Kind == KindData && len(d.Nonce) != nonceSize {
		return nil, errors.New("数据包缺少 nonce")
	}
	buf := make([]byte, 0, 8+len(d.Src)+len(d.Dst)+nonceSize+len(d.Payload))
	buf = append(buf, packetMagic...)
	buf = append(buf, packetVersion, d.Kind, byte(len(d.Dst)))
	buf = append(buf, d.Dst...)
	buf = append(buf, byte(len(d.Src)))
	buf = append(buf, d.Src...)
	if d.Kind == KindData {
		buf = append(buf, d.Nonce...)
	}
	buf = append(buf, d.Payload...)
	if len(buf) > MaxPacket {
		return nil, fmt.Errorf("封包过大: %d 字节", len(buf))
	}
	return buf, nil
}

func ParseDatagram(b []byte) (Datagram, error) {
	var d Datagram
	if len(b) < 8 || string(b[:4]) != packetMagic {
		return d, errBadPacket
	}
	if b[4] != packetVersion {
		return d, fmt.Errorf("不支持的组网协议版本 %d", b[4])
	}
	d.Kind = b[5]
	off := 6
	dstLen := int(b[off])
	off++
	if off+dstLen+1 > len(b) || dstLen > maxNodeIDLen {
		return d, errBadPacket
	}
	d.Dst = string(b[off : off+dstLen])
	off += dstLen
	srcLen := int(b[off])
	off++
	if off+srcLen > len(b) || srcLen > maxNodeIDLen {
		return d, errBadPacket
	}
	d.Src = string(b[off : off+srcLen])
	off += srcLen
	if d.Kind == KindData {
		if off+nonceSize > len(b) {
			return d, errBadPacket
		}
		d.Nonce = b[off : off+nonceSize]
		off += nonceSize
	}
	d.Payload = b[off:]
	return d, nil
}

// seal 用节点间共享密钥加密一个 IP 包，返回随机 nonce 与密文。
func seal(key *[KeySize]byte, plain []byte) ([]byte, []byte, error) {
	aead, err := newAEAD(key)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	return nonce, aead.Seal(nil, nonce, plain, nil), nil
}

// open 解密对端发来的 IP 包；密文被篡改或密钥不匹配都会失败。
func open(key *[KeySize]byte, nonce, ciphertext []byte) ([]byte, error) {
	if len(nonce) != nonceSize {
		return nil, errBadPacket
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, errors.New("解密失败：密钥不匹配或数据被篡改")
	}
	return plain, nil
}

func newAEAD(key *[KeySize]byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}
