package otp

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Check the public provisioning, storage and authentication paths together.
func TestCounterProvisioning(t *testing.T) {
	const seed = "gezd-gnbv gy3t qojq gezdgnbvgy3tqojq"
	s, err := Parse(seed)
	if err != nil {
		t.Fatal(err)
	}
	if s.Code(time.Unix(59, 0)) != "287082" || s.Remaining(time.Unix(59, 500000000)) != 500*time.Millisecond || s.Remaining(time.Unix(60, 0)) != 30*time.Second || !reflect.DeepEqual(s.Next(), s) {
		t.Fatal("incorrect TOTP defaults")
	}
	s.Kind, s.Issuer, s.Account = HOTP, "ACME & Co", "ops/%2F"
	for _, expected := range strings.Fields("755224 287082 359152 969429 338314 254676 287922 162583 399871 520489") {
		stored, err := Parse(s.String())
		if err != nil || !reflect.DeepEqual(s, stored) {
			t.Fatalf("counter %d did not round-trip", s.Counter)
		}
		if stored.Code(time.Time{}) != expected || stored.Remaining(time.Now()) != 0 {
			t.Fatalf("counter %d", s.Counter)
		}
		s = stored.Next()
	}
}

func TestClockProvisioning(t *testing.T) {
	const seed = "1234567890123456789012345678901234567890123456789012345678901234"
	for _, v := range []struct {
		name    string
		keySize int
		codes   string
	}{
		{"sha1", 20, "94287082 07081804 65353130"},
		{"sha256", 32, "46119246 68084774 77737706"},
		{"sha512", 64, "90693936 25091201 47863826"},
	} {
		s, err := Parse("otpauth://totp/A:ops?issuer=B&digits=8&algorithm=" + v.name + "&secret=" + seedEncoding.EncodeToString([]byte(seed[:v.keySize])))
		if err != nil {
			t.Fatal(err)
		}
		if s.Issuer != "B" || s.Account != "ops" {
			t.Fatal("account label")
		}
		times := []int64{59, 1111111109, 20000000000}
		for i, want := range strings.Fields(v.codes) {
			if got := s.Code(time.Unix(times[i], 0)); got != want {
				t.Errorf("%s at %d: %s", v.name, times[i], got)
			}
		}
	}
	s, err := Parse("otpauth://totp/monthly?digits=7&period=60&secret=MZXW6YTBOJTG633C")
	if err != nil || s.Remaining(time.Unix(62, 0)) != 58*time.Second || len(s.Code(time.Unix(62, 0))) != 7 {
		t.Fatal("custom timing or width")
	}
}

func TestProvisioningErrorsAndChallenges(t *testing.T) {
	const base = "otpauth://totp/team?secret=MZXW6YTBOJTG633C"
	for _, v := range []struct {
		input string
		want  error
	}{
		{"  ", ErrEmpty}, {"abc", ErrSecret}, {"#^", ErrSecret}, {strings.Repeat("A", 1700), ErrSecret},
		{"otpauth://totp/", ErrNoSecretKey}, {"otpauth://other/", ErrScheme},
		{base + "&digits=5", ErrParameter}, {base + "&period=3601", ErrParameter}, {base + "&algorithm=MD5", ErrParameter},
		{"otpauth://hotp/user?secret=MZXW6YTBOJTG633C&counter=-2", ErrParameter},
	} {
		if _, err := Parse(v.input); !errors.Is(err, v.want) {
			t.Errorf("%s, got %v", v.want, err)
		}
	}
	for _, q := range []string{"Enter MFA token", "OTP", "Verification code", "动态口令", "請提供驗證碼", "請輸入一次性密碼"} {
		if !LooksLikeQuestion(q) {
			t.Errorf("missed %q", q)
		}
	}
	for _, q := range []string{"Password:", "Login:", "登入密碼", "登录口令", ""} {
		if LooksLikeQuestion(q) {
			t.Errorf("matched %q", q)
		}
	}
}
