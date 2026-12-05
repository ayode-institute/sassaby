// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package mount

import (
	"github.com/ayode-institute/sassaby/internal/store"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Exercise real kernel symlink traversal, rather than substituting Store.Read
// for the user's ln -s / cat workflow. Every mount and file is test-owned.
func TestMountedBoundarySymlinks(t *testing.T) {
	if os.Getenv("SASSABY_FUSE_TEST") != "1" {
		t.Skip("requires explicit FUSE test opt-in")
	}
	source, parent := t.TempDir(), t.TempDir()
	point := filepath.Join(parent, "sassaby")
	if err := os.Mkdir(point, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := store.New(source, store.Options{Padding: 10})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	server, err := Start(point, s, 0022, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := server.Unmount(); err != nil {
			t.Error(err)
		}
		server.Wait()
	}()
	script := `set -eu
cd "$1"
assert_data() {
    actual=$(head -n 1 "$1")
    if test "$actual" != "$2"; then
        printf 'unexpected data from %s: got %s, want %s\n' "$1" "$actual" "$2" >&2
        exit 1
    fi
}
printf '%s\n' '{"dataValue":"old","jsonl":7}' '{"dataValue":"recent","jsonl":8}' > sassaby/@table
assert_data 'sassaby/@table._first' 0
assert_data 'sassaby/@table._last' 1
assert_data 'sassaby/@table[_first].dataValue' '"old"'
assert_data 'sassaby/@table[_last].dataValue' '"recent"'
ln -s '@table[_last].dataValue' sassaby/mostRecentDataValue
cat sassaby/mostRecentDataValue > "$1/observed"
cmp "$1/observed" 'sassaby/@table[1].dataValue'
test "$(readlink sassaby/mostRecentDataValue)" = '@table[_last].dataValue'
assert_data sassaby/mostRecentDataValue '"recent"'
ln -s "$1/sassaby/@table[_first].dataValue" sassaby/firstDataValue
assert_data sassaby/firstDataValue '"old"'
ln -s '@table._last' sassaby/lastPosition
assert_data sassaby/lastPosition 1
ln -s '@table._first' sassaby/firstPosition
assert_data sassaby/firstPosition 0
ln -s '@table[_last]' sassaby/lastRecord
cmp sassaby/lastRecord 'sassaby/@table[1]'
ln -s '@table[_last].jsonl' sassaby/jsonlField
assert_data sassaby/jsonlField 8
# Keep old readers open while a new record is appended.
exec 3< sassaby/mostRecentDataValue
exec 4< sassaby/lastPosition
printf '%s\n' '{"dataValue":"newest","jsonl":9}' > 'sassaby/@table[_count]'
assert_data sassaby/mostRecentDataValue '"newest"'
assert_data sassaby/lastPosition 2
assert_data sassaby/firstPosition 0
assert_data sassaby/jsonlField 9
cat <&3 > "$1/snapshot"
cmp "$1/snapshot" "$1/observed"
test "$(head -n 1 <&4)" = 1
exec 3<&-
exec 4<&-
# Writes and removals through bracket references resolve the current edge.
printf '%s\n' '"updated"' > sassaby/mostRecentDataValue
assert_data 'sassaby/@table[2].dataValue' '"updated"'
rm 'sassaby/@table[_last]'
assert_data sassaby/mostRecentDataValue '"recent"'
assert_data sassaby/lastPosition 1
rm 'sassaby/@table[_first]'
assert_data sassaby/firstDataValue '"recent"'
assert_data sassaby/lastPosition 0
printf '%s\n' '{"dataValue":"replacement"}' > sassaby/@table
assert_data sassaby/mostRecentDataValue '"replacement"'
# Relative targets, directory aliases and chains keep kernel semantics.
mkdir sassaby/nested
ln -s '../@table[_last].dataValue' sassaby/nested/value
assert_data sassaby/nested/value '"replacement"'
ln -s nested sassaby/nestedAlias
ln -s '../@table[_first].dataValue' sassaby/nestedAlias/first
assert_data sassaby/nested/first '"replacement"'
ln -s mostRecentDataValue sassaby/chained
assert_data sassaby/chained '"replacement"'
ln -s @table sassaby/@alias
assert_data 'sassaby/@alias[_last].dataValue' '"replacement"'
# @ aliases are tables; plain names may refer to selected values, not tables.
if ln -s '@table[_last]' sassaby/@notATable; then exit 1; fi
if ln -s @table sassaby/notAValue; then exit 1; fi
if ln -s /etc/passwd sassaby/outside; then exit 1; fi
if ln -s '../@table[_last]' sassaby/escape; then exit 1; fi
if printf '0\n' > sassaby/lastPosition; then exit 1; fi
if cat 'sassaby/@table._last.dataValue'; then exit 1; fi
# Versioned links become stale after a mutation.
token=$(tail -n 1 sassaby/@table | sed -n 's/.*"fileVersion":"\([^"]*\)".*/\1/p')
test -n "$token"
ln -s "@table[_last].dataValue=$token" sassaby/checked
assert_data sassaby/checked '"replacement"'
printf '%s\n' '{"dataValue":"next"}' > 'sassaby/@table[_count]'
if cat sassaby/checked; then exit 1; fi
# Missing/empty tables produce no first or last position or selected record.
ln -s '@missing[_last].dataValue' sassaby/dangling
test -L sassaby/dangling
if cat sassaby/dangling; then exit 1; fi
printf '%s\n' '{"dataValue":"arrived"}' > sassaby/@missing
assert_data sassaby/dangling '"arrived"'
printf '' > sassaby/@table
for helper in '._first' '._last' '[_first]' '[_last]'; do
    if cat "sassaby/@table$helper"; then exit 1; fi
done
if cat sassaby/mostRecentDataValue; then exit 1; fi
printf '%s\n' '{"dataValue":"back"}' > 'sassaby/@table[_count]'
assert_data sassaby/mostRecentDataValue '"back"'
ln -s loop sassaby/loop
if cat sassaby/loop; then exit 1; fi
# Renaming and unlinking an alias must preserve the target table.
mv sassaby/mostRecentDataValue sassaby/renamed
assert_data sassaby/renamed '"back"'
rm sassaby/renamed
assert_data 'sassaby/@table[_last].dataValue' '"back"'
printf 'PASS: dynamic first/last positions, record selectors, and ln -s / cat workflow\n'
`
	out, err := exec.Command("bash", "-c", script, "sassaby-test", parent).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Log(string(out))
}
