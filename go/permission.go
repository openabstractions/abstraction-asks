package asks

import (
	"errors"
	"github.com/openabstractions/abstraction-asks/go/typedpermission"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	wire "github.com/openabstractions/abstraction-asks/go/abstraction/asks/api"
	identity "github.com/openabstractions/abstraction-identity"
	"github.com/openabstractions/abstraction-identity/remote"
)

type PermissionTarget = wire.PermissionTarget
type PermissionRequest = wire.PermissionRequest

const PermissionContentWrite = typedpermission.PermissionContentWrite
const PermissionContentRead = typedpermission.PermissionContentRead

// PairedPermission is the existing closed input/output first-use effect.
// Every secondary target is uniquely determined by this primary tuple.
func PairedPermission(action, resource string) bool {
	return typedpermission.PairedPermission(action, resource)
}

func permissionString(s string, max int) bool {
	return s != "" && len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// NormalizePermissionTarget uses identity's subject spelling, shared by rights.
// Normalization happens at trusted admission and delegation creation, never
// by changing a persisted target during a read.
func NormalizePermissionTarget(t PermissionTarget) (PermissionTarget, error) {
	if !permissionString(t.Account, 128) || !permissionString(t.Program, 4096) ||
		!permissionString(t.Action, 128) || strings.ContainsAny(t.Action, " \t") || !permissionString(t.Resource, 1024) {
		return PermissionTarget{}, errors.New("asks: invalid permission target")
	}
	// A paired runtime supplies this structured target after mTLS admission.
	// This syntax neither describes a native executable nor proves pairing.
	if strings.HasPrefix(t.Program, remote.SubjectPrefix) {
		if !remote.ValidSubjectProgram(t.Program) {
			return PermissionTarget{}, errors.New("asks: invalid remote permission program")
		}
		return t, nil
	}
	// A first-use question about a box targets every box of its app,
	// box:<app>, compared by its exact bytes (ASK-B1, rights RIGHTS-B1).
	if strings.HasPrefix(t.Program, identity.BoxSubjectPrefix) {
		if !identity.ValidBoxAppSubject(t.Program) {
			return PermissionTarget{}, errors.New("asks: invalid box permission program")
		}
		return t, nil
	}
	t.Program = identity.NormalizeSubjectProgram(t.Program)
	if !ValidPermissionTarget(t) || identity.UnresolvedShortName(t.Program) {
		return PermissionTarget{}, errors.New("asks: invalid permission program")
	}
	return t, nil
}

func ValidPermissionTarget(t PermissionTarget) bool {
	return typedpermission.ValidPermissionTarget(t, permissionValidators())
}

// NewPermissionRequest constructs the complete existing effect from its primary.
func NewPermissionRequest(t PermissionTarget) (PermissionRequest, error) {
	t, err := NormalizePermissionTarget(t)
	if err != nil {
		return PermissionRequest{}, err
	}
	p := PermissionRequest{Targets: []PermissionTarget{t}}
	if PairedPermission(t.Action, t.Resource) {
		paired := t
		paired.Action = PermissionContentRead
		p.Targets = append(p.Targets, paired)
	}
	return p, nil
}

// ValidPermissionRequest checks persisted syntax and the uniquely fixed pair.
// It performs no filesystem normalization and accepts no independent secondary.
func ValidPermissionRequest(p PermissionRequest) bool {
	return typedpermission.ValidPermissionRequest(p, permissionValidators())
}

// ProviderPermissionName recognizes only the complete fixed provider pair.
// It proves no current catalogue membership, setup, grant or answering right.
func ProviderPermissionName(p PermissionRequest) (string, bool) {
	return typedpermission.ProviderPermissionName(p, permissionValidators())
}

// PermissionForRecord reads trusted occurrence data. Only records without the
// structured field take the explicit legacy English reader. Invalid structured
// data never falls back to presentation text.
func PermissionForRecord(account string, r Record) (PermissionRequest, bool) {
	if r.Key != FirstUseKey {
		return PermissionRequest{}, false
	}
	if r.Permission != nil {
		if !ValidPermissionRequest(*r.Permission) || r.Permission.Targets[0].Account != account {
			return PermissionRequest{}, false
		}
		p := *r.Permission
		p.Targets = slices.Clone(p.Targets)
		return p, true
	}
	if !r.legacyPermission {
		return PermissionRequest{}, false
	}
	return typedpermission.LegacyPermission(account, r.Key, r.About, r.Text, permissionValidators())
}

// LegacyPermission reads an explicitly selected old wire record. It is for
// compatibility with an older service that refused ReadQuestionAsker, never
// a fallback for missing or malformed structured data from a current service.
func LegacyPermission(account, key, about, text string) (PermissionRequest, bool) {
	return typedpermission.LegacyPermission(account, key, about, text, permissionValidators())
}
