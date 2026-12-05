// © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
// SPDX-License-Identifier: MIT
//
// Licensed under the MIT License. See LICENSE in the repository root.
// https://ayode.institute

package jsonvalue

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// Prefix accepts complete JSON streams and streams which could become valid
// by appending more bytes. Complete streams also receive our strict validation.
// This is intended for sequential writes, not arbitrary in-place overwrites.
func Prefix(b []byte) error {
	bom := []byte{0xef, 0xbb, 0xbf}
	if len(b) < len(bom) && bytes.HasPrefix(bom, b) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(b, bom)))
	for {
		var raw json.RawMessage
		err := d.Decode(&raw)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if errors.Is(err, io.EOF) {
			_, err = Parse(b)
			return err
		}
		if err != nil {
			return err
		}
	}
}
