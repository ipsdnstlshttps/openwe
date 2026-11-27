package warp

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
)

const initialSize = 1252

func initialPacket(ctx context.Context, serverName string) ([]byte, error) {
	var dcid, scid [8]byte
	rand.Read(dcid[:])
	rand.Read(scid[:])

	client := tls.QUICClient(&tls.QUICConfig{TLSConfig: &tls.Config{
		MinVersion: tls.VersionTLS13, ServerName: serverName, NextProtos: []string{"h3"},
		CurvePreferences: []tls.CurveID{tls.X25519},
	}})
	defer client.Close()
	// initial_source_connection_id transport parameter.
	client.SetTransportParameters(append([]byte{0x0f, byte(len(scid))}, scid[:]...))
	if err := client.Start(ctx); err != nil {
		return nil, errors.New("WARP: не удалось создать QUIC ClientHello")
	}
	var hello []byte
	for event := client.NextEvent(); event.Kind != tls.QUICNoEvent; event = client.NextEvent() {
		if event.Kind == tls.QUICWriteData && event.Level == tls.QUICEncryptionLevelInitial {
			hello = append(hello, event.Data...)
		}
	}
	if len(hello) == 0 {
		return nil, errors.New("WARP: пустой QUIC ClientHello")
	}

	const pnSize = 2
	header := []byte{0xc0 | (pnSize - 1), 0, 0, 0, 1, byte(len(dcid))}
	header = append(header, dcid[:]...)
	header = append(header, byte(len(scid)))
	header = append(header, scid[:]...)
	header = append(header, 0) // no Retry token
	payloadLength := initialSize - len(header) - 2
	header = appendVarint16(header, payloadLength)
	pnOffset := len(header)
	header = append(header, 0, 0)
	payload := []byte{0x06, 0} // CRYPTO frame, offset zero
	payload = appendVarint16(payload, len(hello))
	payload = append(payload, hello...)
	padding := payloadLength - pnSize - 16 - len(payload)
	if padding < 0 {
		return nil, errors.New("WARP: QUIC ClientHello не помещается в Initial")
	}
	payload = append(payload, make([]byte, padding)...)

	aead, iv, hp := initialKeys(dcid[:])
	packet := aead.Seal(header, iv, payload, header)
	var mask [aes.BlockSize]byte
	hp.Encrypt(mask[:], packet[pnOffset+4:pnOffset+4+aes.BlockSize])
	packet[0] ^= mask[0] & 0x0f
	for i := range pnSize {
		packet[pnOffset+i] ^= mask[i+1]
	}
	return packet, nil
}

// QUIC v1 initial keys from RFC 9001, section 5.2.
func initialKeys(dcid []byte) (cipher.AEAD, []byte, cipher.Block) {
	salt := []byte{0x38, 0x76, 0x2c, 0xf7, 0xf5, 0x59, 0x34, 0xb3, 0x4d, 0x17, 0x9a, 0xe6, 0xa4, 0xc8, 0x0c, 0xad, 0xcc, 0xbb, 0x7f, 0x0a}
	initial, _ := hkdf.Extract(sha256.New, dcid, salt)
	client := expandInitial(initial, "client in", 32)
	key, _ := aes.NewCipher(expandInitial(client, "quic key", 16))
	aead, _ := cipher.NewGCM(key)
	hp, _ := aes.NewCipher(expandInitial(client, "quic hp", 16))
	return aead, expandInitial(client, "quic iv", 12), hp
}

func expandInitial(secret []byte, label string, size int) []byte {
	label = "tls13 " + label
	info := binary.BigEndian.AppendUint16(nil, uint16(size))
	info = append(info, byte(len(label)))
	info = append(info, label...)
	info = append(info, 0)
	key, _ := hkdf.Expand(sha256.New, secret, string(info), size)
	return key
}

func appendVarint16(buf []byte, value int) []byte {
	return binary.BigEndian.AppendUint16(buf, 0x4000|uint16(value))
}
