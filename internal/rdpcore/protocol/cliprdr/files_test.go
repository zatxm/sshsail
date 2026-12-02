package cliprdr

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestClipboardFileOfferAndRangePacket(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "资料📄.txt")
	if err := os.WriteFile(file, []byte("abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	snap, offer, err := buildSnapshot([]string{dir}, true)
	if err != nil || offer.Folders != 1 || offer.Files != 1 || offer.Bytes != 6 {
		t.Fatalf("offer %v: %v", offer, err)
	}
	pdu, flags, payload, err := decodePDU(snap.descriptorResponse())
	if err != nil || pdu != CBFormatDataResponse || flags != CBResponseOK {
		t.Fatal("incorrect descriptor response")
	}
	files, err := decodeRemoteFileList(payload)
	if err != nil || len(files) != 2 || files[1].Name != filepath.Base(dir)+string(rune(92))+filepath.Base(file) || !files[1].HasSize || files[1].Size != 6 {
		t.Fatalf("received %v: %v", files, err)
	}
	q := contentQuery{index: 1, stream: 7, operation: FileContentsRange, size: 9, offset: 2}
	pdu, flags, payload, err = decodePDU(snap.answer(q))
	if err != nil || pdu != CBFileContentsResponse || flags != CBResponseOK ||
		len(payload) != 8 || binary.LittleEndian.Uint32(payload) != 7 || string(payload[4:]) != "cdef" {
		t.Fatalf("incorrect range response %x (%v)", payload, err)
	}
	if err := os.Rename(file, filepath.Join(dir, "original.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("xyzabc"), 0o600); err != nil {
		t.Fatal(err)
	}
	if snap.answer(q) != nil {
		t.Fatal("replacement file reused the original selection's access")
	}
}
