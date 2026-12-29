// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import "github.com/mssr87/synsp/internal/datasets"

type InputRecord struct {
	Path           string `json:"path,omitempty"`
	URL            string `json:"url,omitempty"`
	ResolvedURL    string `json:"resolved_url,omitempty"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ChecksumStatus string `json:"checksum_status,omitempty"`
	Dataset        string `json:"dataset,omitempty"`
	Version        string `json:"version,omitempty"`
	ETag           string `json:"etag,omitempty"`
	Override       bool   `json:"override,omitempty"`
}

type SourceRecord struct {
	DatasetStrategy string                    `json:"dataset_strategy,omitempty"`
	Mode            string                    `json:"mode"`
	InputDir        string                    `json:"input_dir,omitempty"`
	Preset          *datasets.ID              `json:"preset,omitempty"`
	JobID           string                    `json:"job_id,omitempty"`
	Target          *TargetRecord             `json:"target,omitempty"`
	Config          *InputRecord              `json:"config,omitempty"`
	Files           map[string]InputRecord    `json:"files"`
	PresetOverrides map[string]PresetOverride `json:"preset_overrides,omitempty"`
}

type PresetOverride struct {
	datasets.ID
	ExpectedSHA256    string `json:"expected_sha256"`
	ReplacementFile   string `json:"replacement_file,omitempty"`
	ReplacementConfig bool   `json:"replacement_config,omitempty"`
}
