package main

import (
	"testing"

	"ofam.dev/ochazuke/rulecheck"
)

// TestRules runs ochazuke's hiddenkeys and deadkeys checks over o-services'
// runtime: a hidden default row may not take a key that did something at the
// same place without it. testdata/rules/places.json holds the places of every
// noun as a running mtm recorded them (noun, ancestors, modal; the "service."
// namespace is dropped from each noun, since mtm mounts the nouns with it and
// this runtime names them without it), so the pages, trees and forms the
// fixture does not build are walked too. The other checks have their own tests
// and baselines.
func TestRules(t *testing.T) {
	opened := []string{}
	f, _, _, _, _ := twoPortService()
	a, _ := testApp(t, f, noMetadata(t), &opened)
	places, err := rulecheck.LoadPlaces("testdata/rules/places.json")
	if err != nil {
		t.Fatal(err)
	}
	rulecheck.Check(t, rulecheck.Config{
		Runtime: a.r,
		Places:  places,
		Off: map[string]string{
			"names":    "TestNoNewNameBranches holds it",
			"refusals": "no refusecheck baseline here; not part of this check",
			"lexicon":  "TestLexicon holds it",
			"nouns":    "TestNouns holds it",
		},
	})
}
