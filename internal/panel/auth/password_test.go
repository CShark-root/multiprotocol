package auth

import "testing"

func TestInvalidPasswordParameters(t *testing.T) {
	const prefix = "$argon2id$v=19$"
	const suffix = "$MTIzNDU2Nzg$MTIzNDU2Nzg5MDEyMzQ1Ng"
	for _, params := range []string{"m=65536,t=0,p=2", "m=65536,t=3,p=0", "m=131073,t=3,p=2", "m=65536,t=11,p=2", "m=65536,t=3,p=2junk"} {
		if ok, err := VerifyPassword("test", prefix+params+suffix); ok || err != errBadHash {
			t.Errorf("invalid parameters %q: ok=%v err=%v", params, ok, err)
		}
	}
}

func TestHashAndVerify(t *testing.T) {
	h := HashPassword("correct horse battery staple")
	if h == HashPassword("correct horse battery staple") {
		t.Fatal("hashes must be salted")
	}
	ok, err := VerifyPassword("correct horse battery staple", h)
	if err != nil || !ok {
		t.Fatalf("valid password rejected: ok=%v err=%v", ok, err)
	}
	ok, err = VerifyPassword("wrong", h)
	if err != nil || ok {
		t.Fatalf("wrong password accepted: ok=%v err=%v", ok, err)
	}
	if _, err := VerifyPassword("x", "$bcrypt$whatever"); err == nil {
		t.Fatal("malformed hash must be an error")
	}
}
