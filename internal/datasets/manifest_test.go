// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

func TestManifestRequiresArtifactSize(t *testing.T) {
	var entry Artifact
	data := `{"url":"https://datasets.example.org/empty","sha256":"` + fmt.Sprintf("%x", sha256.Sum256(nil)) + `"}`
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		t.Fatal(err)
	}
	if err := entry.normalize(); err == nil {
		t.Fatal("accepted a missing artifact size")
	}
}
