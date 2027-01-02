package main

import (
	"archive/zip"
	"debug/pe"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/tools/manifest"
	"github.com/vivaui/viva/tools/winpkg"
	windowsnetwork "motty/tools/windows-system-network"
)

//go:embed menu.nsh
var menuInclude string

func main() {
	program := flag.String("program", "", "prebuilt Windows amd64 motty.exe")
	pkg := flag.String("msix", "", "Explorer command package")
	output := flag.String("out", "", "output NSIS installer")
	signTool := flag.String("signtool", "", "Windows SDK signtool.exe")
	prototype := flag.Bool("unsigned-prototype", false, "allow an unsigned test MSIX")
	flag.Parse()
	if err := build(*program, *pkg, *output, *signTool, *prototype); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build(program, pkg, output, signTool string, prototype bool) error {
	if program == "" || output == "" || (pkg != "" && !prototype && signTool == "") {
		return errors.New("provide -program and -out; -msix also requires -signtool or -unsigned-prototype")
	}
	if pkg != "" && !prototype {
		verify := exec.Command(signTool, "verify", "/pa", pkg)
		if logs, err := verify.CombinedOutput(); err != nil {
			return fmt.Errorf("verify Explorer MSIX signature: %w\n%s", err, logs)
		}
	}
	var err error
	for _, path := range []*string{&program, &pkg, &output} {
		if *path == "" {
			continue
		}
		*path, err = filepath.Abs(*path)
		if err != nil {
			return err
		}
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	config, err := manifest.Load(root)
	if err != nil {
		return err
	}
	if config.Windows.InstallScope() != "user" {
		return errors.New("the Explorer command installer requires user scope")
	}
	image, err := pe.Open(program)
	if err != nil {
		return err
	}
	machine := image.Machine
	image.Close()
	if machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return errors.New("the Explorer command installer requires an amd64 Motty executable")
	}
	windows, err := winpkg.ProgramWindows(program)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "motty-context-installer-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	icon, _, err := winpkg.LoadIcon(config.Path(config.App.Icon))
	if err != nil {
		return err
	}
	iconPath := filepath.Join(scratch, "motty.ico")
	if err := os.WriteFile(iconPath, icon, 0o600); err != nil {
		return err
	}
	networkScript := filepath.Join(scratch, "motty-system-network-install.ps1")
	if err := os.WriteFile(networkScript, windowsnetwork.InstallerScript, 0o600); err != nil {
		return err
	}
	files := []winpkg.ExtraFile{{Source: networkScript, Destination: "motty-system-network-install.ps1"}}
	if pkg != "" {
		files = append(files, winpkg.ExtraFile{Source: pkg, Destination: "MottyExplorerCommand.msix"},
			winpkg.ExtraFile{Source: config.Path("tools/windows-context-menu/register.ps1"), Destination: "motty-explorer-register.ps1"})
		// Sparse package assets are resolved against the external location.
		payload, err := externalPayload(pkg, scratch)
		if err != nil {
			return err
		}
		files = append(files, payload...)
	}
	for _, path := range []string{"LICENSE.txt", "x64/arm64/OpenConsole.exe", "x64/conpty.dll", "x64/x64/OpenConsole.exe"} {
		files = append(files, winpkg.ExtraFile{Source: config.Path("internal/localshell/conpty/" + path), Destination: "conpty/" + path})
	}
	var fileTypes []winpkg.FileType
	for _, entry := range config.App.FileTypes {
		if len(entry.Extensions) > 0 {
			fileTypes = append(fileTypes, winpkg.FileType{Name: entry.Name, Extensions: entry.Extensions})
		}
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(output), "motty-context-*.exe")
	if err != nil {
		return err
	}
	temporary.Close()
	defer os.Remove(temporary.Name())
	script := winpkg.Script{
		Name: config.App.Name, ID: config.App.ID, Version: config.App.Version,
		Scope: config.Windows.InstallScope(), Publisher: config.Windows.Publisher, URL: config.Windows.URL,
		Executable: config.App.Executable + ".exe", Program: program, Arch: "amd64",
		Output: temporary.Name(), Icon: iconPath, Windows: windows,
		URLSchemes: config.App.URLSchemes, FileTypes: fileTypes, Files: files,
	}
	source, err := script.Generate()
	if err != nil {
		return err
	}
	adapted, err := addSections(string(source), pkg != "")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "menu.nsh"), []byte(menuInclude), 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "network.nsh"), windowsnetwork.InstallerSection, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "installer.nsi"), []byte(adapted), 0o600); err != nil {
		return err
	}
	makensis, err := winpkg.Find()
	if err != nil {
		return err
	}
	command := exec.Command(makensis, "-INPUTCHARSET", "UTF8", "-NOCD", "-V2", "installer.nsi")
	command.Dir = scratch
	if logs, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("compile NSIS installer: %w\n%s", err, logs)
	}
	return os.Rename(temporary.Name(), output)
}

func externalPayload(pkg, directory string) ([]winpkg.ExtraFile, error) {
	archive, err := zip.OpenReader(pkg)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	var files []winpkg.ExtraFile
	for _, name := range []string{"MottyExplorerCommand.dll", "Logo.png", "Logo44.png", "Logo150.png"} {
		reader, err := archive.Open(name)
		if err != nil {
			return nil, fmt.Errorf("find sparse package payload %s: %w", name, err)
		}
		path := filepath.Join(directory, name)
		output, err := os.Create(path)
		if err != nil {
			reader.Close()
			return nil, err
		}
		_, copyErr := io.Copy(output, reader)
		if err := errors.Join(copyErr, output.Close(), reader.Close()); err != nil {
			return nil, err
		}
		files = append(files, winpkg.ExtraFile{Source: path, Destination: name})
	}
	return files, nil
}

func addSections(source string, explorer bool) (string, error) {
	const uninstall = "Section \"Uninstall\"\n  Call un.EnsureClosed"
	macros := "!include \"network.nsh\""
	sections := "!insertmacro MottyNetworkSection\n"
	if explorer {
		macros += "\n!include \"menu.nsh\""
		sections += "!insertmacro MottyExplorerSections\n" + uninstall + "\n  !insertmacro MottyExplorerRun Remove Abort"
	} else {
		sections += uninstall
	}
	for _, hook := range []struct{ anchor, replacement string }{
		{"!insertmacro MUI_PAGE_INSTFILES", "!insertmacro MUI_PAGE_COMPONENTS\n!insertmacro MUI_PAGE_INSTFILES"},
		{"!insertmacro MUI_LANGUAGE \"SimpChinese\"", "!insertmacro MUI_LANGUAGE \"SimpChinese\"\n" + macros},
		{uninstall, sections},
	} {
		if strings.Count(source, hook.anchor) != 1 {
			return "", fmt.Errorf("Viva installer structure changed at %q", hook.anchor)
		}
		source = strings.Replace(source, hook.anchor, hook.replacement, 1)
	}
	if !explorer {
		return source, nil
	}
	start := strings.Index(source, "Function .onInit\n")
	if start < 0 {
		return "", errors.New("Viva installer is missing .onInit")
	}
	end := strings.Index(source[start:], "\nFunctionEnd")
	if end < 0 {
		return "", errors.New("Viva installer .onInit has no end")
	}
	at := start + end
	// Section constants become available after the sections are declared.
	init := source[start:at] + "\n  !insertmacro MottyExplorerRestoreSelection\nFunctionEnd"
	return source[:start] + source[at+len("\nFunctionEnd"):] + "\n" + init + "\n", nil
}
