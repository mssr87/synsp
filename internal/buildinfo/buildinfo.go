// SPDX-License-Identifier: GPL-3.0-or-later

// Package buildinfo reports the versions recorded in a SynSP binary.
package buildinfo

import "runtime/debug"

// Release builds supply these values when the source snapshot has no Git metadata.
var releaseVersion, sourceRevision string

type Info struct {
	SynSPVersion  string `json:"synsp_version"`
	SynSPRevision string `json:"synsp_revision,omitempty"`
	SynSPModified bool   `json:"synsp_modified"`
	GoFANTVersion string `json:"gofant_version"`
}

func Read() Info {
	info := Info{SynSPVersion: "devel", GoFANTVersion: "unknown"}
	build, ok := debug.ReadBuildInfo()
	if ok {
		if version := build.Main.Version; version != "" && version != "(devel)" {
			info.SynSPVersion = version
		}
		for _, setting := range build.Settings {
			switch setting.Key {
			case "vcs.revision":
				info.SynSPRevision = setting.Value
			case "vcs.modified":
				info.SynSPModified = setting.Value == "true"
			}
		}
		for _, dep := range build.Deps {
			if dep.Path != "github.com/mssr87/gofant" {
				continue
			}
			info.GoFANTVersion = dep.Version
			if dep.Replace != nil {
				info.GoFANTVersion += " (replaced by " + dep.Replace.Path + " " + dep.Replace.Version + ")"
			}
			break
		}
	}
	if releaseVersion != "" {
		info.SynSPVersion = releaseVersion
	}
	if sourceRevision != "" {
		info.SynSPRevision = sourceRevision
	}
	return info
}
