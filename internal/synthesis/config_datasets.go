// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import "strings"

type DatasetRole struct {
	Name, Filename, Label, Key string
}

func DatasetRoles() []DatasetRole {
	return []DatasetRole{
		{"grid", "grid.moo", "MARCS grid", "marcs/grid/barbuy-pfant"},
		{"ionization", "absoru2.dat", "Ionization table", "hydrogen/ionization/pfant"},
		{"hydrogen-lines", "hmap.dat", "Hydrogen line catalog", "hydrogen/line-catalog/pfant"},
		{"atomic-lines", "atoms.dat", "Atomic line catalog", "atomic/line-catalog/pfant"},
		{"atomic-partitions", "partit.dat", "Atomic partitions", "atomic/partition-functions/pfant"},
		{"molecules", "molecules.dat", "Molecular catalog", "molecular/line-catalog/pfant"},
		{"abundances", "abonds.dat", "Elemental abundances", "composition/abundances/"},
		{"dissociation", "dissoc.dat", "Dissociation table", "composition/dissociation/"},
	}
}

func DatasetFitsRole(name, key string) bool {
	for _, role := range DatasetRoles() {
		if role.Name == name {
			if strings.HasSuffix(role.Key, "/") {
				return key != role.Key && strings.HasPrefix(key, role.Key)
			}
			return role.Key == key
		}
	}
	return false
}
