package experiment

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
)

// maxJPEGSize は 1 枚の JPEG として受け付ける最大サイズ。異常なストリームでメモリを使い切らないための上限。
const maxJPEGSize = 16 << 20

var errJPEGTooLarge = errors.New("JPEG が大きすぎます")

// readJPEG は r から JPEG を 1 枚読み出す。
// FFmpeg の image2pipe（mjpeg）出力のように JPEG が連続して流れてくるストリームを想定する。
// マーカー構造を解析して EOI を検出するため、データ中の 0xFFD9 を誤検出しない。
// ストリームが JPEG の境界で終わった場合は io.EOF を返す。
func readJPEG(r *bufio.Reader) ([]byte, error) {
	var buf bytes.Buffer

	// SOI (FF D8) を探す。先頭のゴミは読み飛ばす。
	if err := skipToSOI(r); err != nil {
		return nil, err
	}
	buf.Write([]byte{0xFF, 0xD8})

	for {
		marker, err := readMarker(r, &buf)
		if err != nil {
			return nil, unexpected(err)
		}
		switch {
		case marker == 0xD9: // EOI
			return buf.Bytes(), nil
		case marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7): // 長さを持たないマーカー
			continue
		}
		// 長さ付きセグメント
		if err := copySegment(r, &buf); err != nil {
			return nil, unexpected(err)
		}
		if marker == 0xDA { // SOS: 以降はエントロピー符号化データ
			if err := copyEntropyData(r, &buf); err != nil {
				return nil, unexpected(err)
			}
		}
		if buf.Len() > maxJPEGSize {
			return nil, errJPEGTooLarge
		}
	}
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

func skipToSOI(r *bufio.Reader) error {
	prevFF := false
	for {
		b, err := r.ReadByte()
		if err != nil {
			return err
		}
		if prevFF && b == 0xD8 {
			return nil
		}
		prevFF = b == 0xFF
	}
}

// readMarker は次のマーカー (FF xx) を読み、xx を返す。フィルバイト (FF FF ...) は読み飛ばす。
func readMarker(r *bufio.Reader, buf *bytes.Buffer) (byte, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	if b != 0xFF {
		return 0, fmt.Errorf("JPEG マーカーが不正です: 0x%02X", b)
	}
	for {
		b, err = r.ReadByte()
		if err != nil {
			return 0, err
		}
		if b != 0xFF {
			break
		}
	}
	buf.Write([]byte{0xFF, b})
	return b, nil
}

func copySegment(r *bufio.Reader, buf *bytes.Buffer) error {
	var lenBytes [2]byte
	if _, err := io.ReadFull(r, lenBytes[:]); err != nil {
		return err
	}
	n := int(lenBytes[0])<<8 | int(lenBytes[1])
	if n < 2 {
		return fmt.Errorf("JPEG セグメント長が不正です: %d", n)
	}
	buf.Write(lenBytes[:])
	_, err := io.CopyN(buf, r, int64(n-2))
	return err
}

// copyEntropyData はエントロピー符号化データを次のマーカーの直前までコピーする。
// FF 00（バイトスタッフィング）と RSTn (FF D0〜D7) はデータの一部として扱う。
func copyEntropyData(r *bufio.Reader, buf *bytes.Buffer) error {
	for {
		b, err := r.Peek(1)
		if err != nil {
			return err
		}
		if b[0] != 0xFF {
			buf.WriteByte(b[0])
			_, _ = r.Discard(1)
			if buf.Len() > maxJPEGSize {
				return errJPEGTooLarge
			}
			continue
		}
		pair, err := r.Peek(2)
		if err != nil {
			return err
		}
		if pair[1] == 0x00 || (pair[1] >= 0xD0 && pair[1] <= 0xD7) {
			buf.Write(pair)
			_, _ = r.Discard(2)
			continue
		}
		// 次のマーカーの開始。読み進めずに呼び出し元に任せる。
		return nil
	}
}
