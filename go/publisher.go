package asks

import (
	"encoding/json"

	"github.com/openabstractions/abstraction-asks/go/typedpermission"
	rights "github.com/openabstractions/abstraction-rights/go"

	identity "github.com/openabstractions/abstraction-identity"
)

// Publisher is the requesting program's code signer as the admitting service
// verified it at admission (ASK-A6). Subject names the signer; Trusted is the
// platform trust policy's verdict. Description and OriginalName are the
// program's signed version resource (FileDescription and OriginalFilename),
// present only with a trusted signature. The zero value records no evidence.
type Publisher struct {
	Subject      string
	Trusted      bool
	Description  string
	OriginalName string
	// Image is the requesting program's image at admission
	// (rights.ObserveAsker). A first-use question's record keeps it for the
	// Allow to pin; it is never on the wire.
	Image *rights.AskerImage
}

// MarshalJSON saves the signer evidence without Image, so the records that
// keep a Publisher open in releases whose strict readers know only the signer
// fields. Image stays readable, so a record saved with it still opens.
func (p Publisher) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Subject      string
		Trusted      bool
		Description  string
		OriginalName string
	}{p.Subject, p.Trusted, p.Description, p.OriginalName})
}

// CodePublisher is the publisher evidence of a platform code verification.
// A string that is too long, invalid UTF-8, or carries a control or format
// character (which could make a prompt name another signer or program) is not
// recorded. The version resource is recorded only for a trusted signature.
func CodePublisher(code identity.Code) Publisher {
	return Publisher{Subject: code.Subject, Trusted: code.Trusted,
		Description: code.Description, OriginalName: code.OriginalName}.recorded()
}

// recorded is the publisher as the Book keeps it: each string bounded, and the
// version resource only beside a trusted signature.
func (p Publisher) recorded() Publisher {
	r := typedpermission.RecordPublisher(typedpermission.Publisher{Subject: p.Subject, Trusted: p.Trusted, Description: p.Description,
		OriginalName: p.OriginalName})
	out := Publisher{Subject: r.Subject, Trusted: r.Trusted, Description: r.Description, OriginalName: r.OriginalName}
	if p.Image.Valid() {
		image := *p.Image
		out.Image = &image
	}
	return out
}
func validRecordedPublisher(r *Record) bool {
	p := Publisher{Subject: r.Publisher, Trusted: r.PublisherTrusted, Description: r.ProgramDescription, OriginalName: r.ProgramOriginalName}
	return p.recorded() == p
}
