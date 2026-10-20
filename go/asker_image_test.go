package asks

import (
	"strings"
	"testing"
	"time"

	"github.com/openabstractions/abstraction-identity/listen"
	rights "github.com/openabstractions/abstraction-rights/go"
)

// The first admission's image stands: a caller joining the pending first-use
// question with another image leaves the record's AskerImage unchanged, and an
// image that does not validate is not kept.
func TestJoinerKeepsTheFirstAskersImage(t *testing.T) {
	b, _ := ordinaryBook(t)
	program := choiceActorPath(t, "asker.exe")
	permission, err := NewPermissionRequest(PermissionTarget{Account: b.owner, Program: program, Action: PermissionContentWrite, Resource: "output:image"})
	if err != nil {
		t.Fatal(err)
	}
	image := func(digit string) *rights.AskerImage {
		return &rights.AskerImage{Account: b.owner, Program: program, Digest: strings.Repeat(digit, 64), Size: 10, At: time.Now().UTC().Format(rights.StampFormat)}
	}
	first, second := image("a"), image("b")
	if !first.Valid() {
		t.Fatalf("the test image does not validate: %+v", first)
	}
	asked, outcome, err := b.AskPermissionFrom("runtime", "runtime", "permission", permission, listen.Seen{}, Publisher{Image: first})
	if err != nil || outcome != "pending" || asked.AskerImage == nil || asked.AskerImage.Digest != first.Digest {
		t.Fatalf("the first admission: %+v %s %v", asked.AskerImage, outcome, err)
	}
	joined, _, err := b.AskPermissionFrom("runtime", "runtime", "permission", permission, listen.Seen{}, Publisher{Image: second})
	if err != nil || joined.ID != asked.ID || joined.AskerImage == nil || joined.AskerImage.Digest != first.Digest {
		t.Fatalf("the joiner replaced the asking image: %+v %v", joined.AskerImage, err)
	}
	read, _, err := b.ObserveApplication("runtime", "permission")
	if err != nil || read.AskerImage == nil || read.AskerImage.Digest != first.Digest {
		t.Fatalf("the kept record: %+v %v", read.AskerImage, err)
	}

	bad := image("c")
	bad.Digest = strings.ToUpper(bad.Digest)
	other, err := NewPermissionRequest(PermissionTarget{Account: b.owner, Program: program, Action: PermissionContentWrite, Resource: "output:video"})
	if err != nil {
		t.Fatal(err)
	}
	if r, _, err := b.AskPermissionFrom("runtime", "runtime", "other", other, listen.Seen{}, Publisher{Image: bad}); err != nil || r.AskerImage != nil {
		t.Fatalf("an invalid image was kept: %+v %v", r.AskerImage, err)
	}
}
