package asks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	cas "github.com/openabstractions/abstraction-cas/go"
)

// BookFileName is the file this version keeps its Book in, under
// ApplicationProfile. PreviousBookFileName is the file of the versions
// before: it is read once, at the first start, and never written or renamed.
// Every new profile gets a new file name, so a version never finds a later
// version's Book in its own file.
const (
	BookFileName         = "application-14.json"
	PreviousBookFileName = "application.json"
)

// unreadableInfix names a Book file this version could not read as a
// whole, kept beside it as <name>.bad-<UTC stamp> by cas.SetAside.
const unreadableInfix = ".bad-"

// sideFileSuffix names the file the oldest set-aside entries move to when
// the Book holds its limit.
const sideFileSuffix = ".set-aside"

// BookFiles names every file of the Book family in the folder dir: the
// previous file, this version's file, its side file and its kept unreadable
// copies. Reset, restore, uninstall and every inventory take all of them in
// one step. The fixed names come back even when the folder cannot be
// listed.
func BookFiles(dir string) ([]string, error) {
	files := []string{filepath.Join(dir, PreviousBookFileName), filepath.Join(dir, BookFileName), filepath.Join(dir, BookFileName+sideFileSuffix)}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return files, nil
	}
	if err != nil {
		return files, err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), BookFileName+unreadableInfix) {
			files = append(files, filepath.Join(dir, entry.Name()))
		}
	}
	return files, nil
}

// BookFileMember reports whether name is the name of a file of the Book
// family, as BookFiles lists them.
func BookFileMember(name string) bool {
	switch name {
	case PreviousBookFileName, BookFileName, BookFileName + sideFileSuffix:
		return true
	}
	rest, kept := strings.CutPrefix(name, BookFileName+unreadableInfix)
	return kept && rest != "" && !strings.ContainsAny(rest, `/\`)
}

// importMark is the state of the previous Book file as this Book last
// recorded it: its SHA-256 and size, or Absent; and Epoch, the epoch of the
// rights decisions file this Book belongs to.
type importMark struct {
	Absent bool   `json:"absent,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Epoch  string `json:"epoch,omitempty"`
}

// sameFile reports whether two marks record the same previous file.
func (m *importMark) sameFile(o *importMark) bool {
	return m != nil && o != nil && m.Absent == o.Absent && m.SHA256 == o.SHA256 && m.Size == o.Size
}

func markOf(data []byte, present bool) *importMark {
	if !present {
		return &importMark{Absent: true}
	}
	sum := sha256.Sum256(data)
	return &importMark{SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
}

// OpenApplicationBook opens the Book in the folder dir. The first start
// finds no BookFileName, reads PreviousBookFileName with this version's
// reader and creates the new file from it in one atomic write, with one
// log line; the previous file is not changed. A previous file this reader
// cannot use gives an empty Book.
func OpenApplicationBook(dir string) (*Book, error) {
	path := filepath.Join(dir, BookFileName)
	previous := filepath.Join(dir, PreviousBookFileName)
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if err := createFromPrevious(path, previous); err != nil {
			return nil, err
		}
	}
	return loadApplicationBook(path, true)
}

func createFromPrevious(path, previous string) error {
	f := importPrevious(path, previous)
	return writeNewBook(path, f)
}

// importPrevious reads the previous file with this version's reader into a
// Book that records the file's state; a file it cannot use gives an empty
// Book, and the file is left as it is.
func importPrevious(path, previous string) book {
	b := &Book{path: previous, application: true}
	data, err := cas.ReadLimit(previous, MaxApplicationFileBytes)
	present := err == nil && data != nil
	var f book
	switch {
	case err != nil && !errors.Is(err, os.ErrNotExist):
		log.Printf("asks: the previous Book %s could not be read (%v); it is left as it is and an empty Book starts", previous, err)
		f, _ = decodeApplication(nil)
		present = true
	case !present:
		f, _ = decodeApplication(nil)
	default:
		owner, ownerErr := currentAccount()
		b.owner = owner
		f, err = decodeApplication(data)
		if err == nil {
			err = errors.Join(ownerErr, b.validatePermissionAccounts(f))
		}
		if err != nil {
			log.Printf("asks: the previous Book %s could not be read (%v); it is left as it is and an empty Book starts", previous, err)
			f, _ = decodeApplication(nil)
		} else {
			log.Printf("asks: the Book %s starts from %s: %d records, %d set aside", path, previous, len(f.Asks), len(f.setAside))
		}
	}
	f.Imported = markOf(data, present)
	return f
}

// writeNewBook creates path holding f under this version's profile; a file
// already there is left as it is.
func writeNewBook(path string, f book) error {
	f.Profile = ApplicationProfile
	if err := validateChoicePartition(f); err != nil {
		return err
	}
	if err := validateNotificationPartition(f); err != nil {
		return err
	}
	return cas.ChangeLimit(path, MaxApplicationFileBytes, func(cur []byte) ([]byte, error) {
		if cur != nil {
			return cur, nil
		}
		return json.Marshal(&f)
	})
}

var laterProfile = regexp.MustCompile(`"profile":"asks-application@([0-9]+)"`)

// laterVersionBook reports whether data names a profile after this
// version's, which a later version wrote.
func laterVersionBook(data []byte) bool {
	var compact bytes.Buffer
	if json.Compact(&compact, data) == nil {
		data = compact.Bytes()
	}
	m := laterProfile.FindSubmatch(data)
	if m == nil {
		return false
	}
	n, err := strconv.Atoi(string(m[1]))
	current, _ := strconv.Atoi(strings.TrimPrefix(ApplicationProfile, "asks-application@"))
	return err == nil && n > current
}

// setAsideUnreadable renames this version's own Book file, which does not
// read as a whole, to <name>.bad-<UTC stamp> under the write lock
// after reading it again, and starts an empty Book in its place.
func (b *Book) setAsideUnreadable(cause error) (book, error) {
	if data, err := cas.ReadLimit(b.path, MaxApplicationFileBytes); err == nil && laterVersionBook(data) {
		return book{}, cause
	}
	kept, err := cas.SetAside(b.path, MaxApplicationFileBytes, func(data []byte) bool {
		_, e := decodeApplication(data)
		return e != nil
	}, time.Now())
	if errors.Is(err, cas.ErrChanged) {
		// The file changed while it was inspected: read it once more and
		// leave it where it is if it still does not read.
		data, e := cas.ReadLimit(b.path, MaxApplicationFileBytes)
		if e != nil {
			return book{}, e
		}
		f, e := decodeApplication(data)
		if e == nil {
			e = b.validatePermissionAccounts(f)
		}
		if e != nil {
			return book{}, e
		}
		logSetAside(f)
		return f, nil
	}
	if err != nil {
		return book{}, errors.Join(cause, err)
	}
	log.Printf("asks: the Book %s could not be read (%v); it is kept as %s and an empty Book starts", b.path, cause, kept)
	previous := filepath.Join(filepath.Dir(b.path), PreviousBookFileName)
	data, readErr := cas.ReadLimit(previous, MaxApplicationFileBytes)
	f, _ := decodeApplication(nil)
	f.Imported = markOf(data, readErr == nil && data != nil || readErr != nil && !errors.Is(readErr, os.ErrNotExist))
	if err := writeNewBook(b.path, f); err != nil {
		return book{}, err
	}
	return b.readApplicationRaw()
}
