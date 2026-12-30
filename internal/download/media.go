package download

import (
	"bytes"
	"fmt"
	"io"
	"os"
)

// detectAudioExtension identifies a container from its magic bytes. It is only a
// first filter; TagLib must still be able to read properties before the file is accepted.
func detectAudioExtension(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 64)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	head = head[:n]
	switch {
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("fLaC")):
		return ".flac", nil
	case len(head) >= 3 && bytes.Equal(head[:3], []byte("ID3")):
		return ".mp3", nil
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		return ".mp3", nil
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return ".wav", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("OggS")):
		if bytes.Contains(head, []byte("OpusHead")) {
			return ".opus", nil
		}
		return ".ogg", nil
	case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
		return ".m4a", nil
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("FORM")) && bytes.Equal(head[8:12], []byte("AIFF")):
		return ".aiff", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("MAC ")):
		return ".ape", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("wvpk")):
		return ".wv", nil
	case len(head) >= 16 && bytes.Equal(head[:16], []byte{0x30, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11, 0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C}):
		return ".wma", nil
	default:
		return "", fmt.Errorf("无法识别的音频格式")
	}
}
