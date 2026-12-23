package substrate

import (
	"slices"
	"strings"
	"testing"
)

func TestReadableLines(t *testing.T) {
	// A boot as the firmware, systemd-boot and IncusOS draw it on a serial console.
	console := "\x1b[2J\x1b[001;001H\x1b[=3h\x1b[2J\x1b[001;001H\x1b[8;042;160t\x1b[2J\x1b[001;001HBdsDxe: loading Boot0006 \"Linux Boot Manager\" from HD(1,GPT)/\\EFI\\systemd\\systemd-bootx64.efi\r\n" +
		"BdsDxe: starting Boot0006 \"Linux Boot Manager\" from HD(1,GPT)/\\EFI\\systemd\\systemd-bootx64.efi\r\n" +
		"systemd-boot@0x101300000 263+4+ga050ed258\r\n" +
		"\x1b[1m\x1b[37m\x1b[40m\x1b[0m\x1b[37m\x1b[40m\r \r\x1b[1m\x1b[37m\x1b[40m\x1b[2J\x1b[001;001H\x1b[020;056H\x1b[1m\x1b[30m\x1b[47m  IncusOS 202612192303  \x1b[021;056H\x1b[1m\x1b[37m\x1b[40m\r\n" +
		"\x1b[1m\x1b[37m\x1b[40m\x1b[0m\x1b[37m\x1b[40mIncusOS is starting...\r\n" +
		"\x1b[?1000l\x1b[?2004l\x1b[?1049h\x1b[22;0;0t\x1b[?1h\x1b=\x1b[?25l\x1b[H\x1b[2J\x1b[>4;2m\x1b[>1u\x1b[1;1H\x1b(B\x1b[m\x1b[40m      \r\n" +
		"\x1b]0;IncusOS\x07node-1\tlogin:\x1b]8;;\x1b\\ \r\n" +
		// A full screen clears two rows, draws them and draws them again, a row's words each at their column.
		"\x1b[H\x1b[2J\x1b[1;1H" + strings.Repeat(" ", 20) + "\x1b[2;1H" + strings.Repeat(" ", 20) +
		"\x1b[1;1Hnode-1.virga.test\x1b[1;71HIncusOS\x1b[1;79H202612192303\x1b[2;1HSystem is starting up" +
		"\x1b[1;1Hnode-1.virga.test\x1b[1;71HIncusOS\x1b[1;79H202612192303\x1b[2;1HSystem is ready\r\n" +
		// A second boot prints what the first did.
		"systemd-boot@0x101300000 263+4+ga050ed258\r\n"

	want := []string{
		`BdsDxe: loading Boot0006 "Linux Boot Manager" from HD(1,GPT)/\EFI\systemd\systemd-bootx64.efi`,
		`BdsDxe: starting Boot0006 "Linux Boot Manager" from HD(1,GPT)/\EFI\systemd\systemd-bootx64.efi`,
		"systemd-boot@0x101300000 263+4+ga050ed258",
		"IncusOS 202612192303",
		"IncusOS is starting...",
		"node-1\tlogin:",
		"System is starting up",
		"node-1.virga.test IncusOS 202612192303",
		"System is ready",
		"systemd-boot@0x101300000 263+4+ga050ed258",
	}

	got := ReadableLines(console)
	if !slices.Equal(got, want) {
		t.Fatalf("ReadableLines() = %q, want %q", got, want)
	}
}
