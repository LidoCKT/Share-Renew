package transferit

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf16"
)

func b64Encode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func b64Decode(s string) ([]byte, error) {
	s = strings.TrimRight(s, "=")
	return base64.RawURLEncoding.DecodeString(s)
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// FileKeyParts splits a 32-byte transfer.it file key into its 16-byte AES key,
// 8-byte CTR nonce, and 8-byte CBC-MAC checksum.
func FileKeyParts(raw []byte) (aesKey, nonce, checksum []byte, err error) {
	if len(raw) != 32 {
		return nil, nil, nil, fmt.Errorf("无效的文件密钥长度: %d（期望 32）", len(raw))
	}
	aesKey = make([]byte, 16)
	for i := 0; i < 16; i++ {
		aesKey[i] = raw[i] ^ raw[i+16]
	}
	nonce = append([]byte(nil), raw[16:24]...)
	checksum = append([]byte(nil), raw[24:32]...)
	return aesKey, nonce, checksum, nil
}

// PackFileKey builds a 32-byte file key from a 16-byte AES key, 8-byte nonce, and 8-byte checksum.
func PackFileKey(aesKey, nonce, checksum []byte) []byte {
	out := make([]byte, 32)
	copy(out[16:24], nonce)
	copy(out[24:32], checksum)
	for i := 0; i < 16; i++ {
		out[i] = aesKey[i] ^ out[i+16]
	}
	return out
}

func encryptECB(key, plain []byte) ([]byte, error) {
	if len(plain)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ECB 明文长度不是 16 的倍数")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(plain))
	for i := 0; i < len(plain); i += aes.BlockSize {
		blk.Encrypt(out[i:i+aes.BlockSize], plain[i:i+aes.BlockSize])
	}
	return out, nil
}

func decryptECB(key, ciphertext []byte) ([]byte, error) {
	if len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("ECB 密文长度不是 16 的倍数")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(ciphertext))
	for i := 0; i < len(ciphertext); i += aes.BlockSize {
		blk.Decrypt(out[i:i+aes.BlockSize], ciphertext[i:i+aes.BlockSize])
	}
	return out, nil
}

// EncryptAttrs encrypts a JSON attribute map with the "MEGA" prefix using AES-128-CBC (zero IV).
func EncryptAttrs(key []byte, attrs map[string]any) (string, error) {
	rawJSON, err := json.Marshal(attrs)
	if err != nil {
		return "", err
	}
	plain := append([]byte("MEGA"), rawJSON...)
	if rem := len(plain) % aes.BlockSize; rem != 0 {
		plain = append(plain, make([]byte, aes.BlockSize-rem)...)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	out := make([]byte, len(plain))
	iv := make([]byte, aes.BlockSize)
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(out, plain)
	return b64Encode(out), nil
}

// DecryptAttrs decrypts a base64url node attribute payload into a map.
func DecryptAttrs(key []byte, enc string) (map[string]any, error) {
	ct, err := b64Decode(enc)
	if err != nil {
		return nil, err
	}
	if len(ct) == 0 || len(ct)%aes.BlockSize != 0 {
		return nil, errors.New("节点属性密文长度无效")
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ct))
	iv := make([]byte, aes.BlockSize)
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(plain, ct)
	plain = bytes.TrimRight(plain, "\x00")
	if !bytes.HasPrefix(plain, []byte("MEGA")) {
		return nil, errors.New("节点属性前缀校验失败")
	}
	var out map[string]any
	if err := json.Unmarshal(plain[4:], &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CTRStream returns an AES-128-CTR stream starting at byte offset pos (must be multiple of 16).
func CTRStream(aesKey, nonce []byte, pos int64) (cipher.Stream, error) {
	blk, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, aes.BlockSize)
	copy(iv[0:8], nonce[0:8])
	binary.BigEndian.PutUint64(iv[8:16], uint64(pos/16))
	return cipher.NewCTR(blk, iv), nil
}

// MegaMAC incrementally computes the transfer.it/MEGA CBC-MAC checksum over plaintext.
type MegaMAC struct {
	blk     cipher.Block
	chunkIV []byte
	curSize int64
	curOff  int64
	curBuf  []byte
	macs    []byte
	total   int64
}

func NewMegaMAC(aesKey, nonce []byte) (*MegaMAC, error) {
	blk, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, 16)
	copy(iv[0:8], nonce[0:8])
	copy(iv[8:16], nonce[0:8])
	return &MegaMAC{
		blk:     blk,
		chunkIV: iv,
		curSize: 128 * 1024,
	}, nil
}

func (m *MegaMAC) flushChunk() {
	if len(m.curBuf) == 0 {
		return
	}
	buf := m.curBuf
	if rem := len(buf) % aes.BlockSize; rem != 0 {
		buf = append(buf, make([]byte, aes.BlockSize-rem)...)
	}
	var last [16]byte
	iv := append([]byte(nil), m.chunkIV...)
	enc := cipher.NewCBCEncrypter(m.blk, iv)
	for i := 0; i < len(buf); i += aes.BlockSize {
		enc.CryptBlocks(last[:], buf[i:i+aes.BlockSize])
	}
	m.macs = append(m.macs, last[:]...)
	m.curBuf = nil
	m.curOff = 0
	if m.curSize < 1024*1024 {
		m.curSize += 128 * 1024
	}
}

func (m *MegaMAC) Write(p []byte) (int, error) {
	written := len(p)
	m.total += int64(written)
	for len(p) > 0 {
		need := int(m.curSize - m.curOff)
		if need <= 0 {
			m.flushChunk()
			continue
		}
		take := len(p)
		if take > need {
			take = need
		}
		m.curBuf = append(m.curBuf, p[:take]...)
		m.curOff += int64(take)
		p = p[take:]
		if m.curOff == m.curSize {
			m.flushChunk()
		}
	}
	return written, nil
}

func (m *MegaMAC) Sum() [8]byte {
	var out [8]byte
	if m.curOff > 0 {
		m.flushChunk()
	}
	if m.total == 0 || len(m.macs) == 0 {
		return out
	}
	var last [16]byte
	iv := make([]byte, aes.BlockSize)
	enc := cipher.NewCBCEncrypter(m.blk, iv)
	for i := 0; i < len(m.macs); i += aes.BlockSize {
		enc.CryptBlocks(last[:], m.macs[i:i+aes.BlockSize])
	}
	for i := 0; i < 4; i++ {
		out[i] = last[i] ^ last[i+4]
		out[i+4] = last[i+8] ^ last[i+12]
	}
	return out
}

// ChunkBoundaries returns the [offset, size] chunk plan matching MEGA CBC-MAC boundaries.
func ChunkBoundaries(totalSize int64) [][2]int64 {
	if totalSize == 0 {
		return nil
	}
	var out [][2]int64
	var pos int64
	size := int64(128 * 1024)
	for pos < totalSize {
		n := size
		if pos+n > totalSize {
			n = totalSize - pos
		}
		out = append(out, [2]int64{pos, n})
		pos += n
		if size < 1024*1024 {
			size += 128 * 1024
		}
	}
	return out
}

// DeriveTransferPassword computes the PBKDF2-HMAC-SHA256 token sent to transfer.it.
func DeriveTransferPassword(xh, password string) (string, error) {
	decoded, err := b64Decode(xh)
	if err != nil {
		return "", fmt.Errorf("无效的 transfer handle: %w", err)
	}
	if len(decoded) < 6 {
		return "", fmt.Errorf("transfer handle 长度不足: %d", len(decoded))
	}
	last6 := decoded[len(decoded)-6:]
	salt := make([]byte, 18)
	copy(salt[0:6], last6)
	copy(salt[6:12], last6)
	copy(salt[12:18], last6)
	key, err := pbkdf2.Key(sha256.New, strings.TrimSpace(password), salt, 100000, 32)
	if err != nil {
		return "", err
	}
	return b64Encode(key), nil
}

// DeriveLoginV2 derives password key (16B) and user hash (uh, b64url) for MEGA v2 accounts.
func DeriveLoginV2(password, saltB64 string) (pwKey []byte, uh string, err error) {
	salt, err := b64Decode(saltB64)
	if err != nil {
		return nil, "", err
	}
	derived, err := pbkdf2.Key(sha512.New, password, salt, 100000, 32)
	if err != nil {
		return nil, "", err
	}
	return derived[0:16], b64Encode(derived[16:32]), nil
}

// packUTF16Words packs text like the legacy MEGA v1 client (4 UTF-16 units per 32-bit word).
func packUTF16Words(s string) []byte {
	units := utf16.Encode([]rune(s))
	nWords := (len(units) + 3) / 4
	if nWords == 0 {
		nWords = 1
	}
	words := make([]uint32, nWords)
	for i, u := range units {
		shift := uint((3 - (i % 4)) * 8)
		words[i/4] |= uint32(u) << shift
	}
	buf := make([]byte, len(words)*4)
	for i, w := range words {
		binary.BigEndian.PutUint32(buf[i*4:i*4+4], w)
	}
	return buf
}

// DeriveLoginV1 derives password key (16B) and user hash (uh, b64url) for legacy pre-2018 MEGA accounts.
func DeriveLoginV1(email, password string) (pwKey []byte, uh string, err error) {
	pwBytes := packUTF16Words(password)
	state := []byte{
		0x93, 0xc4, 0x67, 0xe3, 0x7d, 0xb0, 0xc7, 0xa4,
		0xd1, 0xbe, 0x3f, 0x81, 0x01, 0x52, 0xcb, 0x56,
	}
	// Prebuild 16-byte padded key blocks.
	var keyBlocks []cipher.Block
	for i := 0; i < len(pwBytes); i += 16 {
		var k [16]byte
		copy(k[:], pwBytes[i:])
		blk, e := aes.NewCipher(k[:])
		if e != nil {
			return nil, "", e
		}
		keyBlocks = append(keyBlocks, blk)
	}
	for round := 0; round < 65536; round++ {
		for _, blk := range keyBlocks {
			blk.Encrypt(state, state)
		}
	}

	emailBytes := packUTF16Words(strings.ToLower(email))
	var h [16]byte
	for i, b := range emailBytes {
		h[i%16] ^= b
	}
	hBlk, err := aes.NewCipher(state)
	if err != nil {
		return nil, "", err
	}
	for round := 0; round < 16384; round++ {
		hBlk.Encrypt(h[:], h[:])
	}
	out := make([]byte, 8)
	copy(out[0:4], h[0:4])
	copy(out[4:8], h[8:12])
	return state, b64Encode(out), nil
}

func parseMPI(data []byte) (*big.Int, []byte, error) {
	if len(data) < 2 {
		return nil, nil, errors.New("MPI 数据过短")
	}
	bitLen := int(binary.BigEndian.Uint16(data[0:2]))
	byteLen := (bitLen + 7) / 8
	if len(data) < 2+byteLen {
		return nil, nil, errors.New("MPI 长度越界")
	}
	n := new(big.Int).SetBytes(data[2 : 2+byteLen])
	return n, data[2+byteLen:], nil
}

// DecryptSessionCSID decrypts the RSA-encrypted csid using MEGA's private key (p, q, d, u).
func DecryptSessionCSID(masterKey []byte, privkB64, csidB64 string) (string, error) {
	encPriv, err := b64Decode(privkB64)
	if err != nil {
		return "", err
	}
	privBytes, err := decryptECB(masterKey, encPriv)
	if err != nil {
		return "", err
	}
	p, rest, err := parseMPI(privBytes)
	if err != nil {
		return "", err
	}
	q, rest, err := parseMPI(rest)
	if err != nil {
		return "", err
	}
	d, _, err := parseMPI(rest)
	if err != nil {
		return "", err
	}
	csidRaw, err := b64Decode(csidB64)
	if err != nil {
		return "", err
	}
	c, _, err := parseMPI(csidRaw)
	if err != nil {
		return "", err
	}
	mod := new(big.Int).Mul(p, q)
	m := new(big.Int).Exp(c, d, mod)
	modLen := len(mod.Bytes())
	plain := make([]byte, modLen)
	mBytes := m.Bytes()
	copy(plain[modLen-len(mBytes):], mBytes)

	skip := 0
	if len(plain) > 0 && plain[0] == 0 {
		skip++
		if len(plain) > 1 && plain[1] == 0 {
			skip++
		}
	}
	if len(plain) < skip+43 {
		return "", errors.New("解密后的会话长度不足")
	}
	return b64Encode(plain[skip : skip+43]), nil
}
