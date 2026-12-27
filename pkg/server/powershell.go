package server

import (
	_ "embed"
	"path/filepath"
	"regexp"
	"strings"
)

//go:embed powershell.ps1
var powershellSource string

// powershellScript is powershell.ps1 without comments and blank lines, which
// keeps the command line short.
var powershellScript = strings.TrimSpace(regexp.MustCompile(`(?m)^\s*(#.*)?(\r?\n|\z)`).ReplaceAllString(powershellSource, ""))

// powershellSwitches are the arguments of an interactive PowerShell that can be
// combined with -Command. The value tells whether a parameter follows.
var powershellSwitches = map[string]bool{
	"-nologo": false, "-noprofile": false, "-nop": false, "-noexit": false, "-login": false, "-sta": false, "-mta": false,
	"-executionpolicy": true, "-ep": true, "-ex": true,
}

// launchArgs returns the arguments to start a pane's program with. An
// interactive PowerShell also gets powershell.ps1; one that was given something
// to run, or arguments unknown here, is left alone. The pane keeps its original
// arguments, so none of this is saved.
func launchArgs(command string, args []string) []string {
	name := strings.ToLower(filepath.Base(strings.Trim(command, `"`)))
	if name = strings.TrimSuffix(name, ".exe"); name != "powershell" && name != "pwsh" {
		return args
	}
	for i := 0; i < len(args); i++ {
		if args[i] == "" {
			continue // dropped from the command line as well
		}
		hasValue, known := powershellSwitches[strings.ToLower(args[i])]
		if !known || (hasValue && i+1 == len(args)) {
			return args
		}
		if hasValue {
			i++
		}
	}
	return append(append([]string{}, args...), "-NoExit", "-Command", powershellScript)
}
