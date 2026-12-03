//go:build race

package browser

// raceBuild says the tests run with the race detector, which slows MaskText
// about five times: TestMaskTextIsLinearOnLongRuns keeps its time bound for
// the build planque runs.
const raceBuild = true
