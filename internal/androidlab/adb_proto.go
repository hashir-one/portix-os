package androidlab

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	adbCmdCNXN = 0x4e584e43 // "CNXN"
	adbCmdAUTH = 0x48545541 // "AUTH"
	adbCmdOPEN = 0x4e45504f // "OPEN"
	adbCmdOKAY = 0x59414b4f // "OKAY"
	adbCmdCLSE = 0x45534c43 // "CLSE"
	adbCmdWRTE = 0x45545257 // "WRTE"

	adbAuthToken        = 1
	adbAuthSignature    = 2
	adbAuthRSAPublicKey = 3

	adbProtoVersion = 0x01000000
	adbMaxPayload   = 256 * 1024
)

// ErrADBUnauthorized indicates adbd accepted TCP but has not yet trusted Portix's RSA key.
var ErrADBUnauthorized = errors.New("adb key not authorized — tap Allow on the phone screen")

type adbPacket struct {
	cmd  uint32
	arg0 uint32
	arg1 uint32
	data []byte
}

func adbChecksum(data []byte) uint32 {
	var sum uint32
	for _, b := range data {
		sum += uint32(b)
	}
	return sum
}

func writeADBPacket(w io.Writer, cmd, arg0, arg1 uint32, data []byte) error {
	var hdr [24]byte
	binary.LittleEndian.PutUint32(hdr[0:4], cmd)
	binary.LittleEndian.PutUint32(hdr[4:8], arg0)
	binary.LittleEndian.PutUint32(hdr[8:12], arg1)
	binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(data)))
	binary.LittleEndian.PutUint32(hdr[16:20], adbChecksum(data))
	binary.LittleEndian.PutUint32(hdr[20:24], cmd^0xffffffff)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		_, err := w.Write(data)
		return err
	}
	return nil
}

func readADBPacket(r io.Reader) (*adbPacket, error) {
	var hdr [24]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	cmd := binary.LittleEndian.Uint32(hdr[0:4])
	magic := binary.LittleEndian.Uint32(hdr[20:24])
	if magic != (cmd ^ 0xffffffff) {
		return nil, fmt.Errorf("invalid adb packet magic (cmd=0x%x magic=0x%x)", cmd, magic)
	}
	dataLen := binary.LittleEndian.Uint32(hdr[12:16])
	if dataLen > 4*1024*1024 {
		return nil, fmt.Errorf("adb packet too large: %d bytes", dataLen)
	}
	var data []byte
	if dataLen > 0 {
		data = make([]byte, dataLen)
		if _, err := io.ReadFull(r, data); err != nil {
			return nil, err
		}
	}
	return &adbPacket{
		cmd:  cmd,
		arg0: binary.LittleEndian.Uint32(hdr[4:8]),
		arg1: binary.LittleEndian.Uint32(hdr[8:12]),
		data: data,
	}, nil
}

// encodeAndroidRSAPublicKey serializes a 2048-bit RSA public key into the exact
// 524-byte AOSP RSAPublicKey binary struct, base64-encoded with a user@host label.
func encodeAndroidRSAPublicKey(pub *rsa.PublicKey, label string) ([]byte, error) {
	const numWords = 64 // 2048 bits / 32 bits
	if pub.N.BitLen() != 2048 {
		return nil, fmt.Errorf("expected 2048-bit RSA key, got %d bits", pub.N.BitLen())
	}

	two32 := new(big.Int).Lsh(big.NewInt(1), 32)
	mask32 := new(big.Int).Sub(two32, big.NewInt(1))

	// n0inv = -1 / n[0] mod 2^32
	n0 := new(big.Int).And(pub.N, mask32)
	n0invBig := new(big.Int).ModInverse(n0, two32)
	if n0invBig == nil {
		return nil, errors.New("failed to invert RSA modulus word")
	}
	n0inv := uint32(new(big.Int).Mod(new(big.Int).Neg(n0invBig), two32).Uint64())

	// rr = (2^2048)^2 mod n = 2^4096 mod n
	r := new(big.Int).Lsh(big.NewInt(1), numWords*32)
	rr := new(big.Int).Mod(new(big.Int).Mul(r, r), pub.N)

	buf := make([]byte, 524)
	binary.LittleEndian.PutUint32(buf[0:4], numWords)
	binary.LittleEndian.PutUint32(buf[4:8], n0inv)

	nTmp := new(big.Int).Set(pub.N)
	rrTmp := new(big.Int).Set(rr)
	for i := 0; i < numWords; i++ {
		binary.LittleEndian.PutUint32(buf[8+i*4:12+i*4], uint32(new(big.Int).And(nTmp, mask32).Uint64()))
		nTmp.Rsh(nTmp, 32)
		binary.LittleEndian.PutUint32(buf[8+numWords*4+i*4:12+numWords*4+i*4], uint32(new(big.Int).And(rrTmp, mask32).Uint64()))
		rrTmp.Rsh(rrTmp, 32)
	}
	binary.LittleEndian.PutUint32(buf[520:524], uint32(pub.E))

	b64 := base64.StdEncoding.EncodeToString(buf)
	if label == "" {
		label = "portix@android"
	}
	return []byte(b64 + " " + label + "\x00"), nil
}

func loadOrCreateADBKey(keyDir string) (*rsa.PrivateKey, []byte, error) {
	if err := os.MkdirAll(keyDir, 0700); err != nil {
		return nil, nil, err
	}
	privPath := filepath.Join(keyDir, "adbkey")
	var priv *rsa.PrivateKey
	if pemBytes, err := os.ReadFile(privPath); err == nil {
		block, _ := pem.Decode(pemBytes)
		if block != nil {
			if k, perr := x509.ParsePKCS1PrivateKey(block.Bytes); perr == nil {
				priv = k
			} else if pk, perr2 := x509.ParsePKCS8PrivateKey(block.Bytes); perr2 == nil {
				if rk, ok := pk.(*rsa.PrivateKey); ok {
					priv = rk
				}
			}
		}
	}
	if priv == nil {
		var err error
		priv, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, nil, err
		}
		pemData := pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(priv),
		})
		if err := os.WriteFile(privPath, pemData, 0600); err != nil {
			return nil, nil, err
		}
	}
	pubPayload, err := encodeAndroidRSAPublicKey(&priv.PublicKey, "portix@android")
	if err != nil {
		return nil, nil, err
	}
	_ = os.WriteFile(filepath.Join(keyDir, "adbkey.pub"), pubPayload[:len(pubPayload)-1], 0644)
	return priv, pubPayload, nil
}

type nativeADBConn struct {
	conn       net.Conn
	maxPayload uint32
	nextLocal  uint32
	mu         sync.Mutex
}

func dialNativeADB(addr, keyDir string, allowPubKeyPrompt bool, authWait time.Duration) (*nativeADBConn, error) {
	priv, pubPayload, err := loadOrCreateADBKey(keyDir)
	if err != nil {
		return nil, fmt.Errorf("adb key error: %w", err)
	}
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return nil, err
	}
	closeOnErr := true
	defer func() {
		if closeOnErr {
			_ = conn.Close()
		}
	}()

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := writeADBPacket(conn, adbCmdCNXN, adbProtoVersion, adbMaxPayload, []byte("host::\x00")); err != nil {
		return nil, err
	}

	sentSig := false
	sentPub := false
	for {
		pkt, err := readADBPacket(conn)
		if err != nil {
			if sentPub {
				return nil, ErrADBUnauthorized
			}
			return nil, err
		}
		switch pkt.cmd {
		case adbCmdCNXN:
			maxPay := pkt.arg1
			if maxPay == 0 || maxPay > adbMaxPayload {
				maxPay = adbMaxPayload
			}
			_ = conn.SetDeadline(time.Time{})
			closeOnErr = false
			return &nativeADBConn{
				conn:       conn,
				maxPayload: maxPay,
				nextLocal:  1,
			}, nil

		case adbCmdAUTH:
			if pkt.arg0 != adbAuthToken {
				return nil, fmt.Errorf("unexpected adb auth type: %d", pkt.arg0)
			}
			if !sentSig {
				sig, err := rsa.SignPKCS1v15(rand.Reader, priv, crypto.SHA1, pkt.data)
				if err != nil {
					return nil, err
				}
				sentSig = true
				if err := writeADBPacket(conn, adbCmdAUTH, adbAuthSignature, 0, sig); err != nil {
					return nil, err
				}
				continue
			}
			if !allowPubKeyPrompt {
				return nil, ErrADBUnauthorized
			}
			if !sentPub {
				sentPub = true
				if authWait <= 0 {
					authWait = 25 * time.Second
				}
				_ = conn.SetDeadline(time.Now().Add(authWait))
				if err := writeADBPacket(conn, adbCmdAUTH, adbAuthRSAPublicKey, 0, pubPayload); err != nil {
					return nil, err
				}
				continue
			}
			return nil, ErrADBUnauthorized

		default:
			return nil, fmt.Errorf("unexpected adb handshake command: 0x%x", pkt.cmd)
		}
	}
}

func (c *nativeADBConn) Close() error {
	return c.conn.Close()
}

func (c *nativeADBConn) openStream(service string) (localID, remoteID uint32, err error) {
	localID = c.nextLocal
	c.nextLocal++
	payload := append([]byte(service), 0)
	if err := writeADBPacket(c.conn, adbCmdOPEN, localID, 0, payload); err != nil {
		return 0, 0, err
	}
	for {
		pkt, err := readADBPacket(c.conn)
		if err != nil {
			return 0, 0, err
		}
		switch pkt.cmd {
		case adbCmdOKAY:
			if pkt.arg1 == localID {
				return localID, pkt.arg0, nil
			}
		case adbCmdCLSE:
			if pkt.arg1 == localID {
				return 0, 0, fmt.Errorf("adb rejected stream %q", service)
			}
		}
	}
}

func (c *nativeADBConn) execService(service string, timeout time.Duration) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	localID, remoteID, err := c.openStream(service)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	for {
		pkt, err := readADBPacket(c.conn)
		if err != nil {
			return nil, err
		}
		switch pkt.cmd {
		case adbCmdWRTE:
			if pkt.arg1 == localID {
				out.Write(pkt.data)
				if err := writeADBPacket(c.conn, adbCmdOKAY, localID, remoteID, nil); err != nil {
					return nil, err
				}
			}
		case adbCmdCLSE:
			if pkt.arg1 == localID {
				_ = writeADBPacket(c.conn, adbCmdCLSE, localID, remoteID, nil)
				return out.Bytes(), nil
			}
		}
	}
}

// pushFile streams a local file to remotePath using the ADB sync: SEND protocol.
func (c *nativeADBConn) pushFile(localPath, remotePath string, mode os.FileMode, timeout time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = c.conn.SetDeadline(time.Now().Add(timeout))
	defer func() { _ = c.conn.SetDeadline(time.Time{}) }()

	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()

	localID, remoteID, err := c.openStream("sync:")
	if err != nil {
		return err
	}

	writeSync := func(data []byte) error {
		maxChunk := int(c.maxPayload)
		if maxChunk <= 0 || maxChunk > adbMaxPayload {
			maxChunk = 64 * 1024
		}
		for len(data) > 0 {
			n := len(data)
			if n > maxChunk {
				n = maxChunk
			}
			if err := writeADBPacket(c.conn, adbCmdWRTE, localID, remoteID, data[:n]); err != nil {
				return err
			}
			data = data[n:]
			// Wait for OKAY ack (drain any early WRTE bytes cleanly)
			for {
				pkt, err := readADBPacket(c.conn)
				if err != nil {
					return err
				}
				if pkt.cmd == adbCmdOKAY && pkt.arg1 == localID {
					break
				}
				if pkt.cmd == adbCmdCLSE && pkt.arg1 == localID {
					return errors.New("adb sync stream closed unexpectedly")
				}
			}
		}
		return nil
	}

	spec := fmt.Sprintf("%s,%d", remotePath, uint32(mode.Perm())|0100000)
	var sendMsg bytes.Buffer
	sendMsg.WriteString("SEND")
	_ = binary.Write(&sendMsg, binary.LittleEndian, uint32(len(spec)))
	sendMsg.WriteString(spec)
	if err := writeSync(sendMsg.Bytes()); err != nil {
		return err
	}

	buf := make([]byte, 64*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			var chunk bytes.Buffer
			chunk.WriteString("DATA")
			_ = binary.Write(&chunk, binary.LittleEndian, uint32(n))
			chunk.Write(buf[:n])
			if err := writeSync(chunk.Bytes()); err != nil {
				return err
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}

	var doneMsg [8]byte
	copy(doneMsg[0:4], "DONE")
	binary.LittleEndian.PutUint32(doneMsg[4:8], uint32(time.Now().Unix()))
	if err := writeSync(doneMsg[:]); err != nil {
		return err
	}

	// Read sync response: "OKAY\0\0\0\0" or "FAIL<len><msg>"
	var syncResp bytes.Buffer
	for syncResp.Len() < 8 {
		pkt, err := readADBPacket(c.conn)
		if err != nil {
			return err
		}
		if pkt.cmd == adbCmdWRTE && pkt.arg1 == localID {
			syncResp.Write(pkt.data)
			_ = writeADBPacket(c.conn, adbCmdOKAY, localID, remoteID, nil)
		} else if pkt.cmd == adbCmdCLSE && pkt.arg1 == localID {
			break
		}
	}
	resp := syncResp.Bytes()
	if len(resp) >= 4 && string(resp[:4]) == "FAIL" {
		msgLen := 0
		if len(resp) >= 8 {
			msgLen = int(binary.LittleEndian.Uint32(resp[4:8]))
		}
		msg := ""
		if msgLen > 0 && len(resp) >= 8+msgLen {
			msg = string(resp[8 : 8+msgLen])
		}
		return fmt.Errorf("adb push failed: %s", strings.TrimSpace(msg))
	}
	if len(resp) < 4 || string(resp[:4]) != "OKAY" {
		return fmt.Errorf("unexpected adb sync response: %q", string(resp))
	}

	_ = writeSync([]byte("QUIT\x00\x00\x00\x00"))
	_ = writeADBPacket(c.conn, adbCmdCLSE, localID, remoteID, nil)
	return nil
}
