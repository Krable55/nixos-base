// Package difftest is the whole-handler Python-vs-Go semantic differential (T6c).
//
// It has three separate stages, each failing closed:
//   - fixture generation (corpus.go): a seed becomes a materialised corpus of scenarios;
//   - canonical normalisation (canon.go): one side's raw exchange becomes a Canonical value;
//   - admission (admit.go): canonical pairs are compared and every difference must be a documented
//     divergence (divergences.json) whose cited Go regression test exists.
//
// The harness (harness_test.go) drives the unchanged Python proxy through oracle/server.py and the
// Go server.New in local processes against the same scripted HolyArrs and googlevideo fakes.
package difftest
