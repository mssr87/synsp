// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"errors"
	"fmt"
	"io"
	"io/fs"

	"github.com/mssr87/gofant"
	"github.com/mssr87/gofant/hydrogen"
	"github.com/mssr87/gofant/molecular"
	"github.com/mssr87/gofant/pfantio"
)

// GoFANT v0.1.0's combined reader requires main.dat. Assemble its typed
// inputs using the public PFANT readers when options are supplied separately.
func readPFANTCatalogs(source gridSource, open func(string) (io.ReadCloser, error)) (gofant.Inputs, error) {
	inputs := gofant.Inputs{Grid: source.grid.Grid(), LoadOpacity: source.grid.ReadOpacity}
	var err error
	inputs.Ionization, err = decodePFANTFile(open, "absoru2.dat", pfantio.ReadIonizationTable)
	if err != nil {
		return gofant.Inputs{}, err
	}
	rows, err := decodePFANTFile(open, "hmap.dat", pfantio.ReadHydrogenMap)
	if err != nil {
		return gofant.Inputs{}, err
	}
	inputs.HydrogenLines = make([]hydrogen.Transition, len(rows))
	for i, row := range rows {
		inputs.HydrogenLines[i] = hydrogen.Transition{
			LowerLevel: row.LowerLevel, UpperLevel: row.UpperLevel,
			CenterAngstrom: row.CenterAngstrom, ExcitationEV: row.ExcitationEV, C1: row.C1,
		}
	}
	inputs.AtomicLines, err = decodePFANTFile(open, "atoms.dat", pfantio.ReadAtomicTransitions)
	if err != nil {
		return gofant.Inputs{}, err
	}
	inputs.AtomicPartitions, err = decodePFANTFile(open, "partit.dat", pfantio.ReadAtomicPartitions)
	if err != nil {
		return gofant.Inputs{}, err
	}
	inputs.MolecularSpecies, err = readPFANTMolecules(open)
	if err != nil {
		return gofant.Inputs{}, err
	}
	return inputs, nil
}

func readPFANTComposition(open func(string) (io.ReadCloser, error)) (gofant.Composition, error) {
	abundances, err := open("abonds.dat")
	if err != nil {
		return gofant.Composition{}, fmt.Errorf("open PFANT input abonds.dat: %w", err)
	}
	dissociation, err := open("dissoc.dat")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return gofant.Composition{}, errors.Join(fmt.Errorf("open PFANT input dissoc.dat: %w", err), abundances.Close())
	}
	ratios, table, err := pfantio.ReadAbundancesAndDissociation(abundances, dissociation)
	err = errors.Join(err, abundances.Close())
	if dissociation != nil {
		err = errors.Join(err, dissociation.Close())
	}
	if err != nil {
		return gofant.Composition{}, fmt.Errorf("read PFANT abundances and dissociation: %w", err)
	}
	return gofant.Composition{AbundancesPerHydrogen: ratios, Dissociation: &table}, nil
}

func readPFANTMolecules(open func(string) (io.ReadCloser, error)) ([]molecular.Species, error) {
	list, err := open("mollist.dat")
	if errors.Is(err, fs.ErrNotExist) {
		return decodePFANTFile(open, "molecules.dat", pfantio.ReadMolecularCatalog)
	}
	if err != nil {
		return nil, fmt.Errorf("open PFANT input mollist.dat: %w", err)
	}
	species, err := pfantio.ReadMolecularCatalogList(list, open)
	if err := errors.Join(err, list.Close()); err != nil {
		return nil, fmt.Errorf("read PFANT input mollist.dat: %w", err)
	}
	return species, nil
}

func decodePFANTFile[T any](open func(string) (io.ReadCloser, error), name string, decode func(io.Reader) (T, error)) (T, error) {
	reader, err := open(name)
	if err != nil {
		var zero T
		return zero, fmt.Errorf("open PFANT input %s: %w", name, err)
	}
	value, err := decode(reader)
	if err := errors.Join(err, reader.Close()); err != nil {
		return value, fmt.Errorf("read PFANT input %s: %w", name, err)
	}
	return value, nil
}
