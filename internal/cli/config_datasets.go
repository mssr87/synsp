// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import "strings"

type configDatasetRole struct {
	name, filename, label, key string
}

var configDatasetRoles = []configDatasetRole{
	{"grid", "grid.moo", "MARCS grid", "marcs/grid/barbuy-pfant"},
	{"ionization", "absoru2.dat", "Ionization table", "hydrogen/ionization/pfant"},
	{"hydrogen-lines", "hmap.dat", "Hydrogen line catalog", "hydrogen/line-catalog/pfant"},
	{"atomic-lines", "atoms.dat", "Atomic line catalog", "atomic/line-catalog/pfant"},
	{"atomic-partitions", "partit.dat", "Atomic partitions", "atomic/partition-functions/pfant"},
	{"molecules", "molecules.dat", "Molecular catalog", "molecular/line-catalog/pfant"},
	{"abundances", "abonds.dat", "Elemental abundances", "composition/abundances/"},
	{"dissociation", "dissoc.dat", "Dissociation table", "composition/dissociation/"},
}

func datasetFitsRole(name, key string) bool {
	for _, role := range configDatasetRoles {
		if role.name == name {
			if strings.HasSuffix(role.key, "/") {
				return key != role.key && strings.HasPrefix(key, role.key)
			}
			return role.key == key
		}
	}
	return false
}
