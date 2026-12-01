package secrets

import "testing"

func TestSealOpen(t *testing.T) {
	c, err := New(GenerateKey())
	if err != nil {
		t.Fatal(err)
	}
	sealed := c.Seal("palm", "TOKEN", "s3cret")
	got, err := c.Open("palm", "TOKEN", sealed)
	if err != nil || got != "s3cret" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := c.Open("palm", "OTHER", sealed); err == nil {
		t.Fatal("ciphertext moved to another name should fail")
	}
	other, _ := New(GenerateKey())
	if _, err := other.Open("palm", "TOKEN", sealed); err == nil {
		t.Fatal("wrong key should fail")
	}
}

func TestBadKeys(t *testing.T) {
	for _, k := range []string{"", "not base64!", "c2hvcnQ="} {
		if _, err := New(k); err == nil {
			t.Errorf("New(%q) should fail", k)
		}
	}
}
