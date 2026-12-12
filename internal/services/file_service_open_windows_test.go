//go:build windows

package services

import "testing"

func TestParseWindowsEditorCommand(t *testing.T) {
	workspace := `F:\developer\git\walle agent`
	tests := []struct {
		name    string
		command string
		wantExe string
		wantArg []string
		wantErr bool
	}{
		{
			name:    "quoted executable with file placeholder",
			command: `"C:\Program Files\Code.exe" "%1"`,
			wantExe: `C:\Program Files\Code.exe`,
			wantArg: []string{workspace},
		},
		{
			name:    "path executable with placeholder",
			command: `notepad.exe %1`,
			wantExe: `notepad.exe`,
			wantArg: []string{workspace},
		},
		{
			name:    "appends workspace when command has no placeholder",
			command: `"C:\Tools\editor.exe" --new-window`,
			wantExe: `C:\Tools\editor.exe`,
			wantArg: []string{"--new-window", workspace},
		},
		{name: "empty command", command: " ", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			executable, args, err := parseWindowsEditorCommand(test.command, workspace)
			if test.wantErr {
				if err == nil {
					t.Fatal("expected command parsing to fail")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if executable != test.wantExe || len(args) != len(test.wantArg) {
				t.Fatalf("parsed = (%q, %q), want (%q, %q)", executable, args, test.wantExe, test.wantArg)
			}
			for index := range args {
				if args[index] != test.wantArg[index] {
					t.Fatalf("parsed args = %q, want %q", args, test.wantArg)
				}
			}
		})
	}
}

func TestWindowsTerminalKind(t *testing.T) {
	if got := windowsTerminalKind("{2EACA947-7F5F-4CFA-BA87-8F7FBEEFBE69}", "{E12CFF52-A866-4C77-9A90-F570A7AA2C6B}"); got != "windows_terminal" {
		t.Fatalf("Windows Terminal CLSID = %q", got)
	}
	if got := windowsTerminalKind("{B23D10C0-E52E-411E-9D5B-C09FDF709C7D}", "{B23D10C0-E52E-411E-9D5B-C09FDF709C7D}"); got != "console_host" {
		t.Fatalf("Console Host CLSID = %q", got)
	}
	if got := windowsTerminalKind("{00000000-0000-0000-0000-000000000000}", ""); got != "automatic" {
		t.Fatalf("automatic CLSID = %q", got)
	}
}
