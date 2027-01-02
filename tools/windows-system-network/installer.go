package windowsnetwork

import _ "embed"

//go:embed install.ps1
var InstallerScript []byte

//go:embed network.nsh
var InstallerSection []byte
