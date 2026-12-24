// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package mesh

import (
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const (
	// KeySize 是 X25519 公钥/私钥与对称密钥的字节长度。
	KeySize = 32
	// nonceSize 是 AES-GCM 的随机 nonce 长度。
	nonceSize = 12
	// keyVersion 是密钥文件格式版本。
	keyVersion = 1
)

type keyFile struct {
	Version int    `json:"version"`
	Private string `json:"private"`
	Public  string `json:"public"`
}

// KeyPair 是节点的组网长期密钥（X25519），私钥保存在 <配置>.netkey。
type KeyPair struct {
	Private *ecdh.PrivateKey
}

// PublicBase64 返回可直接写进注册消息的公钥。
func (k KeyPair) PublicBase64() string {
	if k.Private == nil {
		return ""
	}
	return base64.StdEncoding.EncodeToString(k.Private.PublicKey().Bytes())
}

// LoadOrCreateKey 读取组网密钥，不存在时生成并落盘（0600）。
// 密钥丢失会导致其他节点无法解密，因此恢复备份时应一并保留 <配置>.netkey。
func LoadOrCreateKey(path string) (KeyPair, error) {
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		var f keyFile
		if err := json.Unmarshal(data, &f); err != nil {
			return KeyPair{}, fmt.Errorf("组网密钥格式错误: %w", err)
		}
		raw, err := base64.StdEncoding.DecodeString(f.Private)
		if err != nil || len(raw) != KeySize {
			return KeyPair{}, errors.New("组网私钥无效")
		}
		priv, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil {
			return KeyPair{}, fmt.Errorf("组网私钥无效: %w", err)
		}
		return KeyPair{Private: priv}, nil
	case !errors.Is(err, os.ErrNotExist):
		return KeyPair{}, err
	}

	priv, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return KeyPair{}, fmt.Errorf("生成组网密钥: %w", err)
	}
	f := keyFile{
		Version: keyVersion,
		Private: base64.StdEncoding.EncodeToString(priv.Bytes()),
		Public:  base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
	}
	data, err = json.MarshalIndent(f, "", "  ")
	if err != nil {
		return KeyPair{}, err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return KeyPair{}, err
		}
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		return KeyPair{}, fmt.Errorf("写入组网密钥: %w", err)
	}
	return KeyPair{Private: priv}, nil
}

// SharedKey 用静态 ECDH + HKDF-SHA256 派生一对节点之间的对称密钥。
// 双方传入的节点 ID 顺序无关（内部按字典序归一），因此计算结果一致。
func SharedKey(priv *ecdh.PrivateKey, peerPubBase64, selfID, peerID string) ([KeySize]byte, error) {
	var key [KeySize]byte
	if priv == nil {
		return key, errors.New("缺少本机组网私钥")
	}
	raw, err := base64.StdEncoding.DecodeString(peerPubBase64)
	if err != nil || len(raw) != KeySize {
		return key, errors.New("对端组网公钥无效")
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return key, fmt.Errorf("对端组网公钥无效: %w", err)
	}
	secret, err := priv.ECDH(pub)
	if err != nil {
		return key, fmt.Errorf("计算共享密钥: %w", err)
	}
	ids := []string{selfID, peerID}
	sort.Strings(ids)
	info := "mtun-mesh-v1\x00" + ids[0] + "\x00" + ids[1]
	out, err := hkdf.Key(sha256.New, secret, nil, info, KeySize)
	if err != nil {
		return key, err
	}
	copy(key[:], out)
	return key, nil
}
