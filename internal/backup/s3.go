package backup

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func digestHex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func signS3(r *http.Request, p HTTPStore, secret string, data []byte, now time.Time) {
	mac := func(key []byte, msg string) []byte {
		m := hmac.New(sha256.New, key)
		io.WriteString(m, msg)
		return m.Sum(nil)
	}
	stamp := now.UTC().Format("20060102T150405Z")
	day := stamp[:8]
	digest := digestHex(data)
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", digest)
	names := "host;x-amz-content-sha256;x-amz-date"
	var uri strings.Builder
	for _, b := range []byte(r.URL.Path) {
		if b == '/' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b)) {
			uri.WriteByte(b)
		} else {
			fmt.Fprintf(&uri, "%%%02X", b)
		}
	}
	r.URL.RawPath = uri.String()
	cr := strings.Join([]string{r.Method, uri.String(), "", "host:" + r.URL.Host + "\nx-amz-content-sha256:" + digest + "\nx-amz-date:" + stamp + "\n", names, digest}, "\n")
	scope := day + "/" + p.Region + "/s3/aws4_request"
	key := mac(mac(mac(mac([]byte("AWS4"+secret), day), p.Region), "s3"), "aws4_request")
	sig := mac(key, "AWS4-HMAC-SHA256\n"+stamp+"\n"+scope+"\n"+digestHex([]byte(cr)))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+p.User+"/"+scope+", SignedHeaders="+names+", Signature="+hex.EncodeToString(sig))
}
