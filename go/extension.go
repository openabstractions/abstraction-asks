package asks

import (
	"github.com/openabstractions/abstraction-asks/go/catalogue"
	"github.com/openabstractions/abstraction-identity/listen"
)

// ExtensionDisplay is catalogue.ExtensionDisplay: how a person reads a browser
// extension that called the gateway window, pinned on the first-use question
// its call raised (inference ruling 39).
type ExtensionDisplay = catalogue.ExtensionDisplay

// ExtensionDisplayOf is catalogue.ExtensionDisplayOf.
func ExtensionDisplayOf(slots map[string]string) (ExtensionDisplay, bool) {
	return catalogue.ExtensionDisplayOf(slots)
}

// AskPermissionFromExtension is AskPermissionFrom for a refusal of a call a
// browser extension made through the gateway window: the permission's target
// stays the browser program the connection was bound to, and the record shows
// extension.Name() as its asker and pins extension in its retained slots. The
// runtime resolves the display from the origin the person added and the
// browser's own record of the extension.
func (b *Book) AskPermissionFromExtension(scope, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, extension ExtensionDisplay) (Record, string, error) {
	return b.askPermissionFromExtension(scope, requestKey, permission, via, publisher, extension, nil)
}

func (b *Book) askPermissionFromExtension(scope, requestKey string, permission PermissionRequest, via listen.Seen, publisher Publisher, extension ExtensionDisplay, guard *permissionEditGuard) (Record, string, error) {
	if !ValidPermissionRequest(permission) || !catalogue.ValidExtensionDisplay(extension) {
		return Record{}, "invalid", nil
	}
	return b.askPermissionWithGuard(scope, extension.Name(), requestKey, permission, via, publisher, extension.Slots(), guard)
}
