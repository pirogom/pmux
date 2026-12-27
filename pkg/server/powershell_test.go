package server

import (
	"slices"
	"strings"
	"testing"
)

func TestLaunchArgs(t *testing.T) {
	if strings.Contains(powershellScript, "\n#") || strings.Contains(powershellScript, `"`) || !strings.HasPrefix(powershellScript, "& {") {
		t.Errorf("unexpected script:\n%s", powershellScript)
	}
	for _, tc := range []struct {
		command string
		args    []string
		added   bool
	}{
		{"powershell.exe", nil, true},
		{`C:\Windows\System32\WindowsPowerShell\v1.0\PowerShell.EXE`, []string{"-NoLogo", "", "-ExecutionPolicy", "Bypass"}, true},
		{"pwsh", []string{"-nologo"}, true},
		{"powershell.exe", []string{"-NoExit", "-Command", "& {x}"}, false},
		{"powershell.exe", []string{"-File", "a.ps1"}, false},
		{"powershell.exe", []string{"Get-Date"}, false},
		{"powershell.exe", []string{"-ExecutionPolicy"}, false},
		{"cmd.exe", nil, false},
	} {
		got := launchArgs(tc.command, tc.args)
		want := tc.args
		if tc.added {
			want = append(slices.Clone(tc.args), "-NoExit", "-Command", powershellScript)
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s %q: got %q", tc.command, tc.args, got)
		}
	}
}
