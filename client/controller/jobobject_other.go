//go:build !windows
// +build !windows

package controller

func newHarvesterJob() uintptr  { return 0 }
func assignToJob(_ uintptr, _ int) {}
func closeJob(_ uintptr)         {}
func sweepCamoufox()             {}
