package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Azure/azure-extension-platform/pkg/extensionevents"
	"github.com/Azure/azure-extension-platform/pkg/handlerenv"
	"github.com/Azure/azure-extension-platform/pkg/logging"
	"github.com/Azure/run-command-handler-linux/internal/commandProcessor"
	"github.com/Azure/run-command-handler-linux/internal/constants"
	"github.com/Azure/run-command-handler-linux/internal/extensionpolicysettingsrc"
	"github.com/Azure/run-command-handler-linux/internal/files"
	"github.com/Azure/run-command-handler-linux/internal/handlersettings"
	"github.com/Azure/run-command-handler-linux/internal/settings"
	"github.com/Azure/run-command-handler-linux/internal/types"
	"github.com/Azure/run-command-handler-linux/pkg/errorutil"
	"github.com/ahmetb/go-httpbin"
	"github.com/go-kit/kit/log"
	"github.com/stretchr/testify/require"
)

func Test_CopyMrseqFiles_MrseqFilesAreCopied(t *testing.T) {
	root := t.TempDir()
	currentExtensionVersionDirectory := filepath.Join(root, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.8")
	previousExtensionVersionDirectory := filepath.Join(root, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.7")
	t.Setenv(constants.ExtensionPathEnvName, currentExtensionVersionDirectory)
	t.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.7")
	t.Setenv(constants.VersionEnvName, "1.3.8")

	// Create previousExtensionVersionDirectory
	err := os.Mkdir(previousExtensionVersionDirectory, 0777)
	require.Nil(t, err)

	// Create currentExtensionVersionDirectory
	err = os.Mkdir(currentExtensionVersionDirectory, 0777)
	require.Nil(t, err)

	files, err := ioutil.ReadDir(currentExtensionVersionDirectory)
	require.NoError(t, err)
	require.Equal(t, 0, len(files))

	createMrseqFile(filepath.Join(previousExtensionVersionDirectory, "1.mrseq"), "0", t)
	createMrseqFile(filepath.Join(previousExtensionVersionDirectory, "ABCD.mrseq"), "1", t)
	createMrseqFile(filepath.Join(previousExtensionVersionDirectory, "2345.mrseq"), "0", t)
	createMrseqFile(filepath.Join(previousExtensionVersionDirectory, "RC0804_0.mrseq"), "5", t)
	createMrseqFile(filepath.Join(previousExtensionVersionDirectory, "asdfsad.mrseq"), "20", t)
	require.NoError(t, os.WriteFile(filepath.Join(previousExtensionVersionDirectory, "abc.txt"), nil, 0644)) // this should not be copied to currentExtensionVersionDirectory

	statusSubdirectory := "status"
	previousStatusDirectory := filepath.Join(previousExtensionVersionDirectory, statusSubdirectory)
	// Create previousStatusDirectory
	err = os.Mkdir(previousStatusDirectory, 0777)
	require.Nil(t, err)

	// Only two status files are available. The rest of the 3 status files should be created during Update operation which would have dummy status.
	// Dummy status files would be created to prevent poll status timeouts for already executed Run Commands after upgrade.
	require.NoError(t, os.WriteFile(filepath.Join(previousStatusDirectory, "1.0.status"), nil, 0644))
	require.NoError(t, os.WriteFile(filepath.Join(previousStatusDirectory, "ABCD.1.status"), nil, 0644))
	require.NoError(t, os.WriteFile(filepath.Join(previousStatusDirectory, "abc.cs"), nil, 0644)) // this should not be copied to currentExtensionVersionDirectory

	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: t.TempDir(),
	}

	extensionLogger := logging.New(nil)
	extensionEventManager := extensionevents.New(extensionLogger, &handlerEnvironment)
	err = CopyStateForUpdate(log.NewContext(log.NewNopLogger()), previousExtensionVersionDirectory, currentExtensionVersionDirectory, extensionEventManager)
	require.Nil(t, err)

	files, err = ioutil.ReadDir(currentExtensionVersionDirectory)
	require.NoError(t, err)
	require.Equal(t, 6, len(files))
	statusDirectoryCount := 0
	mrseqFileCount := 0
	for _, file := range files {
		if file.IsDir() {
			require.Equal(t, "status", file.Name())
			statusDirectoryCount++
		} else {
			require.True(t, strings.HasSuffix(file.Name(), ".mrseq"))
			mrseqFileCount++
		}
	}
	require.Equal(t, 1, statusDirectoryCount)
	require.Equal(t, 5, mrseqFileCount)

	currentStatusDirectory := filepath.Join(currentExtensionVersionDirectory, statusSubdirectory)
	files, err = ioutil.ReadDir(currentStatusDirectory)
	require.NoError(t, err)
	require.Equal(t, 5, len(files))
	for _, file := range files {
		require.True(t, strings.HasSuffix(file.Name(), ".status"))
	}

}

func createMrseqFile(mrseqFilePath string, mrseqNum string, t *testing.T) {
	t.Helper()
	err := os.WriteFile(mrseqFilePath, []byte(mrseqNum), 0644)
	require.Nil(t, err)
}

func Test_commandsExist(t *testing.T) {
	// we expect these subcommands to be handled
	expect := []string{"install", "enable", "disable", "uninstall", "update"}
	for _, c := range expect {
		_, ok := Cmds[c]
		if !ok {
			t.Fatalf("cmd '%s' is not handled", c)
		}
	}
}

func Test_commands_shouldReportStatus(t *testing.T) {
	// - certain extension invocations are supposed to write 'N.status' files and some do not.

	// these subcommands should NOT report status
	require.False(t, Cmds["install"].ShouldReportStatus, "install should not report status")
	require.False(t, Cmds["uninstall"].ShouldReportStatus, "uninstall should not report status")

	// these subcommands SHOULD report status
	require.True(t, Cmds["enable"].ShouldReportStatus, "enable should report status")
	require.False(t, Cmds["disable"].ShouldReportStatus, "disable should report status")
	require.False(t, Cmds["update"].ShouldReportStatus, "update should report status")
}

func Test_checkAndSaveSeqNum_fails(t *testing.T) {
	// pass in invalid seqnum format
	_, err := checkAndSaveSeqNum(log.NewNopLogger(), 0, "/non/existing/dir")
	require.NotNil(t, err)
	requireCommandCode(t, errorutil.Os_FailedToWriteSequenceNumber, err)
	require.Contains(t, err.Error(), `failed to save sequence number`)
}

func Test_checkAndSaveSeqNum(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	fp := filepath.Join(dir, "seqnum")
	defer os.RemoveAll(dir)

	nop := log.NewNopLogger()

	// no sequence number, 0 comes in.
	shouldExit, err := checkAndSaveSeqNum(nop, 0, fp)
	require.Nil(t, err)
	require.False(t, shouldExit)

	// file=0, seq=0 comes in. (should exit)
	shouldExit, err = checkAndSaveSeqNum(nop, 0, fp)
	require.Nil(t, err)
	require.True(t, shouldExit)

	// file=0, seq=1 comes in.
	shouldExit, err = checkAndSaveSeqNum(nop, 1, fp)
	require.Nil(t, err)
	require.False(t, shouldExit)

	// file=1, seq=1 comes in. (should exit)
	shouldExit, err = checkAndSaveSeqNum(nop, 1, fp)
	require.Nil(t, err)
	require.True(t, shouldExit)

	// file=1, seq=0 comes in. (should exit)
	shouldExit, err = checkAndSaveSeqNum(nop, 1, fp)
	require.Nil(t, err)
	require.True(t, shouldExit)
}

func Test_update_e2e_cmd(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "deletecmd")
	defer os.RemoveAll(tempDir)

	DataDir, _ = os.MkdirTemp("", "datadir")
	defer os.RemoveAll(DataDir)

	oldVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.8")
	newVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.9")
	err := os.Mkdir(oldVersionDirectory, 0755)
	require.Nil(t, err, "Could not create old version subdirectory")
	err = os.Mkdir(newVersionDirectory, 0755)
	require.Nil(t, err, "Could not create new version subdirectory")
	oldStatusPath := create_folder(t, oldVersionDirectory, constants.StatusFileDirectory)
	newStatusPath := create_folder(t, newVersionDirectory, constants.StatusFileDirectory)
	oldEventsPath := create_folder(t, oldVersionDirectory, constants.ExtensionEventsDirectory)
	newEventsPath := create_folder(t, newVersionDirectory, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, oldStatusPath, oldVersionDirectory, oldEventsPath)

	// We start on the old version
	os.Setenv(constants.ExtensionPathEnvName, oldVersionDirectory)
	os.Setenv(constants.VersionEnvName, "1.3.8")

	// Create two extensions
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk", true, 0)

	// Now, pretend that the extension was updated
	// Step 1: WALA calls Disable on our two extensions
	disable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk")

	// Step 2: WALA will call update
	os.Setenv(constants.VersionEnvName, "1.3.9")
	os.Setenv(constants.ExtensionPathEnvName, newVersionDirectory)
	os.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.8")
	update_handler_env(&fakeEnv, newStatusPath, newVersionDirectory, newEventsPath)
	update_handler(t, fakeEnv, tempDir)

	// Now, WALA will uninstall the old extension
	uninstall_handler(t, fakeEnv, tempDir)

	// Then, WALA will install the new extension
	install_handler(t, fakeEnv, tempDir)

	// Now call enable and verify we did NOT re-execute the script
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", false, 0)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", false, 0)
}

func Test_update_e2e_cmd_test_extension(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "deletecmd")
	defer os.RemoveAll(tempDir)

	DataDir, _ = os.MkdirTemp("", "datadir")
	defer os.RemoveAll(DataDir)

	oldVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.8")
	newVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.9")
	err := os.Mkdir(oldVersionDirectory, 0755)
	require.Nil(t, err, "Could not create old version subdirectory")
	err = os.Mkdir(newVersionDirectory, 0755)
	require.Nil(t, err, "Could not create new version subdirectory")
	oldStatusPath := create_folder(t, oldVersionDirectory, constants.StatusFileDirectory)
	newStatusPath := create_folder(t, newVersionDirectory, constants.StatusFileDirectory)
	oldEventsPath := create_folder(t, oldVersionDirectory, constants.ExtensionEventsDirectory)
	newEventsPath := create_folder(t, newVersionDirectory, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, oldStatusPath, oldVersionDirectory, oldEventsPath)

	// We start on the old version
	os.Setenv(constants.ExtensionPathEnvName, oldVersionDirectory)
	os.Setenv(constants.VersionEnvName, "1.3.8")

	// Create two extensions
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk", true, 0)

	// Now, pretend that the extension was updated
	// Step 1: WALA calls Disable on our two extensions
	disable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk")

	// Step 2: WALA will call update
	os.Setenv(constants.VersionEnvName, "1.3.9")
	os.Setenv(constants.ExtensionPathEnvName, newVersionDirectory)
	os.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.8")
	update_handler_env(&fakeEnv, newStatusPath, newVersionDirectory, newEventsPath)
	update_handler(t, fakeEnv, tempDir)

	// Now, WALA will uninstall the old extension
	uninstall_handler(t, fakeEnv, tempDir)

	// Then, WALA will install the new extension
	install_handler(t, fakeEnv, tempDir)

	// Now call enable and verify we did NOT re-execute the script
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", false, 0)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", false, 0)
}

// This test simulates an update where BOTH immediate run command (IRC) service and  traditional RC are
// updated, but the IRC update fails. Even though IRC fails to update, the traditional run command
// state (.mrseq/.status files) should STILL be migrated to the new version directory so that its
// already-executed sequence numbers are preserved and RC doesn't re-run.
func Test_update_immediateRunCommandFails_traditionalStillUpdates(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "deletecmd")
	defer os.RemoveAll(tempDir)

	DataDir, _ = os.MkdirTemp("", "datadir")
	defer os.RemoveAll(DataDir)

	handlerName := "Microsoft.CPlat.Core.RunCommandHandlerLinux"
	oldVersionDirectory := filepath.Join(tempDir, handlerName+"-1.3.27")
	newVersionDirectory := filepath.Join(tempDir, handlerName+"-1.3.28")
	err := os.Mkdir(oldVersionDirectory, 0755)
	require.Nil(t, err, "Could not create old version subdirectory")
	err = os.Mkdir(newVersionDirectory, 0755)
	require.Nil(t, err, "Could not create new version subdirectory")
	oldStatusPath := create_folder(t, oldVersionDirectory, constants.StatusFileDirectory)
	newStatusPath := create_folder(t, newVersionDirectory, constants.StatusFileDirectory)
	oldEventsPath := create_folder(t, oldVersionDirectory, constants.ExtensionEventsDirectory)
	newEventsPath := create_folder(t, newVersionDirectory, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, oldStatusPath, oldVersionDirectory, oldEventsPath)

	// We start on the old version
	os.Setenv(constants.ExtensionPathEnvName, oldVersionDirectory)
	os.Setenv(constants.VersionEnvName, "1.3.27")

	// Enable a traditional (non-immediate) run command, then disable it (as WALA would before update)
	extName := "traditionalChipmunk"
	enable_extension(t, fakeEnv, oldVersionDirectory, extName, true, 0)
	disable_extension(t, fakeEnv, oldVersionDirectory, extName)

	// Sanity check: the traditional run command has migratable state on the old version
	require.FileExists(t, filepath.Join(oldVersionDirectory, extName+constants.MrSeqFileExtension))
	require.FileExists(t, filepath.Join(oldStatusPath, extName+".0.status"))

	// Step: WALA will call update while moving to the new version
	os.Setenv(constants.VersionEnvName, "1.3.28")
	os.Setenv(constants.ExtensionPathEnvName, newVersionDirectory)
	os.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.27")
	update_handler_env(&fakeEnv, newStatusPath, newVersionDirectory, newEventsPath)

	// Simulate the immediate run command update failing.
	originalImmediateUpdate := immediateUpdate
	updateFailure := errorutil.EnsureClarification(errorutil.Os_FailedToMakeServiceBinaryExecutable, errors.New("simulated immediate run command update failure"))
	immediateUpdate = func(ctx *log.Context, h types.HandlerEnvironment, name string, seqNum int, extensionEvents *extensionevents.ExtensionEventManager) (int, error) {
		return constants.ExitCode_UpgradeInstalledServiceFailed, updateFailure
	}
	defer func() { immediateUpdate = originalImmediateUpdate }()

	// Call update directly (the update_handler helper asserts success, which we cannot guarantee here).
	fakeInstanceView := types.RunCommandInstanceView{}
	metadata := types.NewRCMetadata("", 0, constants.DownloadFolder, tempDir)
	_, _, updateErr, _, _ := CmdUpdate.Functions.Invoke(log.NewContext(log.NewNopLogger()), fakeEnv, &fakeInstanceView, metadata, types.CmdUpdateTemplate)

	// The immediate run command update failed, so update() surfaces that error...
	require.Error(t, updateErr, "immediate run command update was expected to fail")
	require.ErrorIs(t, updateErr, updateFailure)
	requireCommandCode(t, errorutil.Os_FailedToMakeServiceBinaryExecutable, updateErr)

	// ...but the traditional run command state should STILL have been migrated to the new version.
	require.FileExists(t, filepath.Join(newVersionDirectory, extName+constants.MrSeqFileExtension),
		"traditional run command .mrseq should be migrated even when immediate run command update fails")
	require.FileExists(t, filepath.Join(newStatusPath, extName+".0.status"),
		"traditional run command .status should be migrated even when immediate run command update fails")
}

func Test_update_e23_non_problematic_version(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "deletecmd")
	defer os.RemoveAll(tempDir)

	DataDir, _ = os.MkdirTemp("", "datadir")
	defer os.RemoveAll(DataDir)

	oldVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.26")
	newVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.27")
	err := os.Mkdir(oldVersionDirectory, 0755)
	require.Nil(t, err, "Could not create old version subdirectory")
	err = os.Mkdir(newVersionDirectory, 0755)
	require.Nil(t, err, "Could not create new version subdirectory")
	oldStatusPath := create_folder(t, oldVersionDirectory, constants.StatusFileDirectory)
	newStatusPath := create_folder(t, newVersionDirectory, constants.StatusFileDirectory)
	oldEventsPath := create_folder(t, oldVersionDirectory, constants.ExtensionEventsDirectory)
	newEventsPath := create_folder(t, newVersionDirectory, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, oldStatusPath, oldVersionDirectory, oldEventsPath)

	// We start on the old version
	os.Setenv(constants.ExtensionPathEnvName, oldVersionDirectory)
	os.Setenv(constants.VersionEnvName, "1.3.26")

	// Create three extensions
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "stubbornChipmunk", true, 0)

	// Run one of them again to obtain multiple status files
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 1)

	// Now, pretend that the extension was updated
	// Step 1: WALA calls Disable on our two extensions
	disable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "stubbornChipmunk")

	// Step 2: WALA will call update
	os.Setenv(constants.VersionEnvName, "1.3.27")
	os.Setenv(constants.ExtensionPathEnvName, newVersionDirectory)
	os.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.26")
	update_handler_env(&fakeEnv, newStatusPath, newVersionDirectory, newEventsPath)
	update_handler(t, fakeEnv, tempDir)

	// Now, WALA will uninstall the old extension
	uninstall_handler(t, fakeEnv, tempDir)

	// Then, WALA will install the new extension
	install_handler(t, fakeEnv, tempDir)

	// Now call enable and verify we did NOT re-execute the script
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", false, 1)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", false, 0)
	enable_extension(t, fakeEnv, newVersionDirectory, "stubbornChipmunk", false, 0)

	// Run them again with a higher seqNo to ensure they're now executed
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", true, 2)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", true, 1)
	enable_extension(t, fakeEnv, newVersionDirectory, "stubbornChipmunk", true, 1)
}

func Test_udpate_e2e_problematic_version(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "deletecmd")
	defer os.RemoveAll(tempDir)

	DataDir, _ = os.MkdirTemp("", "datadir")
	defer os.RemoveAll(DataDir)

	oldVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.17")
	newVersionDirectory := filepath.Join(tempDir, "Microsoft.CPlat.Core.RunCommandHandlerLinux-1.3.18")
	err := os.Mkdir(oldVersionDirectory, 0755)
	require.Nil(t, err, "Could not create old version subdirectory")
	err = os.Mkdir(newVersionDirectory, 0755)
	require.Nil(t, err, "Could not create new version subdirectory")
	oldStatusPath := create_folder(t, oldVersionDirectory, constants.StatusFileDirectory)
	newStatusPath := create_folder(t, newVersionDirectory, constants.StatusFileDirectory)
	oldEventsPath := create_folder(t, oldVersionDirectory, constants.ExtensionEventsDirectory)
	newEventsPath := create_folder(t, newVersionDirectory, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, oldStatusPath, oldVersionDirectory, oldEventsPath)

	// We start on the old version
	os.Setenv(constants.ExtensionPathEnvName, oldVersionDirectory)
	os.Setenv(constants.VersionEnvName, "1.3.17")

	// Create three extensions
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk", true, 0)
	enable_extension(t, fakeEnv, oldVersionDirectory, "stubbornChipmunk", true, 0)

	// Run one of them again to obtain multiple status files
	enable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk", true, 1)

	// Now, pretend that the extension was updated
	// Step 1: WALA calls Disable on our two extensions
	disable_extension(t, fakeEnv, oldVersionDirectory, "happyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "crazyChipmunk")
	disable_extension(t, fakeEnv, oldVersionDirectory, "stubbornChipmunk")

	// To simulate the bug existing in 1.3.17, delete the mrseq files
	// Don't disable the stubborn chipmunk to test a .mrseq file that for some reason wasn't deleted
	err = os.Remove(filepath.Join(oldVersionDirectory, "happyChipmunk"+constants.MrSeqFileExtension))
	require.Nil(t, err, "Could not delete happyChipmunk.mrseq")
	err = os.Remove(filepath.Join(oldVersionDirectory, "crazyChipmunk"+constants.MrSeqFileExtension))
	require.Nil(t, err, "Could not delete crazyChipmunk.mrseq")

	// Add a malformatted .status file just to mess with the logic
	os.WriteFile(filepath.Join(oldStatusPath, "this.is.a.bad.chipmunk.0.status"), []byte("0"), os.FileMode(0600))

	// Step 2: WALA will call update
	os.Setenv(constants.VersionEnvName, "1.3.18")
	os.Setenv(constants.ExtensionPathEnvName, newVersionDirectory)
	os.Setenv(constants.ExtensionVersionUpdatingFromEnvName, "1.3.17")
	update_handler_env(&fakeEnv, newStatusPath, newVersionDirectory, newEventsPath)
	update_handler(t, fakeEnv, tempDir)

	// Now, WALA will uninstall the old extension
	uninstall_handler(t, fakeEnv, tempDir)

	// Then, WALA will install the new extension
	install_handler(t, fakeEnv, tempDir)

	// Now call enable and verify we did NOT re-execute the script
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", false, 1)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", false, 0)
	enable_extension(t, fakeEnv, newVersionDirectory, "stubbornChipmunk", false, 0)

	// Run them again with a higher seqNo to ensure they're now executed
	enable_extension(t, fakeEnv, newVersionDirectory, "happyChipmunk", true, 2)
	enable_extension(t, fakeEnv, newVersionDirectory, "crazyChipmunk", true, 1)
	enable_extension(t, fakeEnv, newVersionDirectory, "stubbornChipmunk", true, 1)
}

func create_folder(t *testing.T, versionDirectory string, folderName string) string {
	folderPath := filepath.Join(versionDirectory, folderName)
	err := os.Mkdir(folderPath, 0755)
	require.Nil(t, err, "Could not create folder "+folderName)
	return folderPath
}

func update_handler_env(fakeEnv *types.HandlerEnvironment, statusFolder string, configFolder string, eventsFolder string) {
	fakeEnv.HandlerEnvironment.StatusFolder = statusFolder
	fakeEnv.HandlerEnvironment.ConfigFolder = configFolder
	fakeEnv.HandlerEnvironment.EventsFolder = eventsFolder
}

func install_handler(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string) {
	generic_handler_call(t, fakeEnv, tempDir, "install", types.CmdInstallTemplate, CmdInstall)
}

func uninstall_handler(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string) {
	generic_handler_call(t, fakeEnv, tempDir, "uninstall", types.CmdUninstallTemplate, CmdUninstall)
}

func update_handler(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string) {
	generic_handler_call(t, fakeEnv, tempDir, "update", types.CmdUpdateTemplate, CmdUpdate)
}

func generic_handler_call(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string, cmdName string, cmdTemplate types.Cmd, cmd types.Cmd) {
	fakeInstanceView := types.RunCommandInstanceView{}

	metadata := types.NewRCMetadata("", 0, constants.DownloadFolder, tempDir)
	_, _, err, exitCode, cleanup := cmd.Functions.Invoke(log.NewContext(log.NewNopLogger()), fakeEnv, &fakeInstanceView, metadata, cmdTemplate)
	require.Nil(t, cleanup)
	require.Nil(t, err, cmdName+" command should run successfully")
	require.Equal(t, constants.ExitCode_Okay, exitCode)
}

func enable_extension(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string, extName string, shouldExecuteScript bool, seqNo int) {
	fakeInstanceView := types.RunCommandInstanceView{}
	wasCalled := false

	settingsCommon := settings.SettingsCommon{
		ExtensionName:           &extName,
		ProtectedSettingsBase64: "",
		SettingsCertThumbprint:  "SomeProtectedSettingsInBase64",
		PublicSettings: map[string]interface{}{
			"source": map[string]interface{}{
				"script": "echo Hello World!",
			},
			"runAsUser": "",
		},
	}

	handlerSettings := handlersettings.HandlerSettingsFile{
		RuntimeSettings: []handlersettings.RunTimeSettingsFile{
			{
				HandlerSettings: settingsCommon,
			},
		},
	}

	settingsFilePath := filepath.Join(tempDir, extName+"."+strconv.Itoa(seqNo)+".settings")
	file, err := os.Create(settingsFilePath)
	require.Nil(t, err, "Could not create settings file")
	encoder := json.NewEncoder(file)
	err = encoder.Encode(handlerSettings)
	require.Nil(t, err, "Could not serialze settings file")

	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		wasCalled = true
		return nil, 0 // mock behavior
	}

	metadata := types.NewRCMetadata(extName, seqNo, constants.DownloadFolder, tempDir)
	metadata.MostRecentSequence = filepath.Join(tempDir, extName+constants.MrSeqFileExtension)
	metadata.SeqNum = seqNo

	// Call the EnablePre function (Enable is the only function that has one)
	ctx := log.NewContext(log.NewNopLogger())
	err = CmdEnable.Functions.Pre(ctx, fakeEnv, metadata, types.CmdEnableTemplate)

	// If we're not expecting the script to run, then EnablePre will return an error
	if shouldExecuteScript {
		require.Nil(t, err, "EnablePre failed")

		// Call the Enable function
		cleanupCalled := false
		executionCmd := types.CmdEnableTemplate.InitializeFunctions(types.CmdFunctions{
			Cleanup: func(_ *log.Context, _ types.RCMetadata, _ types.HandlerEnvironment, _ string) {
				cleanupCalled = true
			},
		})
		_, _, err, exitCode, cleanup := CmdEnable.Functions.Invoke(ctx, fakeEnv, &fakeInstanceView, metadata, executionCmd)
		require.NotNil(t, cleanup)
		require.Empty(t, cleanup.RunAsUser)
		require.False(t, cleanupCalled, "execution should return a cleanup request rather than call cleanup")
		require.Nil(t, err, "command should run successfully")
		require.Equal(t, constants.ExitCode_Okay, exitCode)

		// Verify whether we should have run the script
		require.Equal(t, shouldExecuteScript, wasCalled)
	} else {
		// Already processed is a control-flow sentinel, not a classified failure.
		require.Equal(t, ErrAlreadyProcessed, err)
		code, classified := errorutil.FindClarification(err)
		require.False(t, classified, "already-processed sentinel must remain unclassified")
		require.Zero(t, code)
	}

	// Report status to create a status file
	err = CmdEnable.Functions.ReportStatus(ctx, fakeEnv, metadata, types.StatusSuccess, types.CmdEnableTemplate, "The chipmunk is satisfied")
	require.Nil(t, err, "ReportStatus failed")

	// Verify we have a .mrseq
	if _, err := os.Stat(metadata.MostRecentSequence); errors.Is(err, os.ErrNotExist) {
		require.Fail(t, extName+".mrseq should exist but does not")
	}
}

func disable_extension(t *testing.T, fakeEnv types.HandlerEnvironment, tempDir string, extName string) {
	fakeInstanceView := types.RunCommandInstanceView{}

	metadata := types.NewRCMetadata(extName, 0, constants.DownloadFolder, tempDir)
	metadata.MostRecentSequence = filepath.Join(tempDir, extName+constants.MrSeqFileExtension)
	_, _, err, _, cleanup := CmdDisable.Functions.Invoke(log.NewContext(log.NewNopLogger()), fakeEnv, &fakeInstanceView, metadata, types.CmdDisableTemplate)
	require.Nil(t, cleanup)
	require.Nil(t, err)

	// The .mrseq should still be here
	if _, err := os.Stat(metadata.MostRecentSequence); errors.Is(err, os.ErrNotExist) {
		require.Fail(t, extName+".mrseq should exist but does not")
	}
}

func Test_runCmd_success(t *testing.T) {
	var script = "date"
	dir, err := os.MkdirTemp("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	// Ensure that the script succeeds
	ExecCmdInDir = func(ctx *log.Context, scriptFilePath, workdir string, cfg *handlersettings.HandlerSettings) (error, int) {
		return nil, 0
	}
	metadata := types.NewRCMetadata("extName", 0, constants.DownloadFolder, DataDir)
	err, exitCode := runCmd(log.NewContext(log.NewNopLogger()), dir, "", &handlersettings.HandlerSettings{
		PublicSettings: handlersettings.PublicSettings{Source: &handlersettings.ScriptSource{Script: script}},
	}, metadata)
	require.Nil(t, err, "command should run successfully")
	require.Equal(t, constants.ExitCode_Okay, exitCode)

	// Check embedded script if saved to file
	_, err = os.Stat(filepath.Join(dir, "script.sh"))
	require.Nil(t, err, "script.sh should exist")
	content, err := ioutil.ReadFile(filepath.Join(dir, "script.sh"))
	require.Nil(t, err, "script.sh read failure")
	require.Equal(t, script, string(content))
}

func Test_runCmd_fail(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	// Ensure that the script fails
	executionFailure := errorutil.EnsureClarification(errorutil.CommandExecution_failureExitCode, errors.New("the chipmunks have risen in revolt"))
	ExecCmdInDir = func(ctx *log.Context, scriptFilePath, workdir string, cfg *handlersettings.HandlerSettings) (error, int) {
		return executionFailure, 42
	}

	metadata := types.NewRCMetadata("extName", 0, constants.DownloadFolder, DataDir)
	err, exitCode := runCmd(log.NewContext(log.NewNopLogger()), dir, "", &handlersettings.HandlerSettings{
		PublicSettings: handlersettings.PublicSettings{Source: &handlersettings.ScriptSource{Script: "non-existing-cmd"}},
	}, metadata)
	require.NotNil(t, err, "command terminated with exit status")
	require.ErrorIs(t, err, executionFailure)
	requireCommandCode(t, errorutil.CommandExecution_failureExitCode, err)
	require.Contains(t, err.Error(), "failed to execute command")
	require.NotEqual(t, constants.ExitCode_Okay, exitCode)
}

func Test_downloadScriptUri(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	srv := httptest.NewServer(httpbin.GetMux())
	defer srv.Close()

	downloadedFilePath, err := downloadScript(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/bytes/10"},
			},
		}, nil)
	require.Nil(t, err)

	// check the downloaded file
	fp := filepath.Join(dir, "10")
	require.Equal(t, fp, downloadedFilePath)
	_, err = os.Stat(fp)
	require.Nil(t, err, "%s is missing from download dir", fp)
}

func Test_downloadArtifacts_Invalid(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	srv := httptest.NewServer(httpbin.GetMux())
	defer srv.Close()

	// The count of public vs protected settings differs
	err = downloadArtifacts(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/bytes/10"},
				Artifacts: []handlersettings.PublicArtifactSource{
					{
						ArtifactId:  1,
						ArtifactUri: srv.URL + "/status/404",
						FileName:    "flipper",
					},
				},
			},
			ProtectedSettings: handlersettings.ProtectedSettings{
				Artifacts: []handlersettings.ProtectedArtifactSource{},
			},
		})

	require.NotNil(t, err)
	requireCommandCode(t, errorutil.InvalidArtifactSpecification, err)
	require.Contains(t, err.Error(), "RunCommand artifact download failed. Reason: Invalid artifact specification. This is a product bug.")

	// ArtifactIds don't match
	err = downloadArtifacts(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/bytes/10"},
				Artifacts: []handlersettings.PublicArtifactSource{
					{
						ArtifactId:  1,
						ArtifactUri: srv.URL + "/status/404",
						FileName:    "flipper",
					},
				},
			},
			ProtectedSettings: handlersettings.ProtectedSettings{
				Artifacts: []handlersettings.ProtectedArtifactSource{
					{
						ArtifactId: 2,
					},
				},
			},
		})

	require.NotNil(t, err)
	requireCommandCode(t, errorutil.InconsistentArtifactSpecification, err)
	require.Contains(t, err.Error(), "RunCommand artifact download failed. Reason: Invalid artifact specification. This is a product bug.")
}

func Test_downloadArtifactsFail(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	srv := httptest.NewServer(httpbin.GetMux())
	defer srv.Close()

	err = downloadArtifacts(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/bytes/10"},
				Artifacts: []handlersettings.PublicArtifactSource{
					{
						ArtifactId:  1,
						ArtifactUri: srv.URL + "/status/404",
						FileName:    "flipper",
					},
				},
			},
			ProtectedSettings: handlersettings.ProtectedSettings{
				Artifacts: []handlersettings.ProtectedArtifactSource{
					{
						ArtifactId: 1,
					},
				},
			},
		})

	require.NotNil(t, err)
	requireCommandCode(t, errorutil.FileDownload_doesNotExist, err)
	require.Contains(t, err.Error(), "failed to download artifact")
}

func Test_downloadArtifacts(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	srv := httptest.NewServer(httpbin.GetMux())
	defer srv.Close()

	err = downloadArtifacts(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/bytes/10"},
				Artifacts: []handlersettings.PublicArtifactSource{
					{
						ArtifactId:  1,
						ArtifactUri: srv.URL + "/bytes/255",
						FileName:    "flipper",
					},
					{
						ArtifactId:  2,
						ArtifactUri: srv.URL + "/bytes/256",
					},
				},
			},
			ProtectedSettings: handlersettings.ProtectedSettings{
				Artifacts: []handlersettings.ProtectedArtifactSource{
					{
						ArtifactId: 1,
					},
					{
						ArtifactId: 2,
					},
				},
			},
		})
	require.Nil(t, err)

	// check the downloaded files
	fp := filepath.Join(dir, "flipper")
	_, err = os.Stat(fp)
	require.Nil(t, err, "%s is missing from download dir", fp)

	fp = filepath.Join(dir, "Artifact2")
	_, err = os.Stat(fp)
	require.Nil(t, err, "%s is missing from download dir", fp)
}

func Test_decodeScript(t *testing.T) {
	testSubject := "bHMK"
	s, info, err := decodeScript(testSubject)

	require.NoError(t, err)
	require.Equal(t, info, "4;3;gzip=0")
	require.Equal(t, s, "ls\n")
}

func Test_decodeScriptGzip(t *testing.T) {
	testSubject := "H4sIACD731kAA8sp5gIAfShLWgMAAAA="
	s, info, err := decodeScript(testSubject)

	require.NoError(t, err)
	require.Equal(t, info, "32;3;gzip=1")
	require.Equal(t, s, "ls\n")
}

func Test_downloadScriptUri_BySASFailsSucceedsByManagedIdentity(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	files.UseMockSASDownloadFailure = true
	handler := func(writer http.ResponseWriter, request *http.Request) {
		if strings.Contains(request.RequestURI, "/samplecontainer/sample.sh?SASToken") {
			writer.WriteHeader(http.StatusOK) // Download successful using managed identity
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(handler))
	defer srv.Close()

	_, err = downloadScript(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/samplecontainer/sample.sh?SASToken"},
			},
			ProtectedSettings: handlersettings.ProtectedSettings{
				SourceSASToken: "SASToken",
				SourceManagedIdentity: &handlersettings.RunCommandManagedIdentity{
					ClientId: "00b64c6a-6dbf-41e0-8707-74132d5cf53f",
				},
			},
		}, nil)
	require.Nil(t, err)
	files.UseMockSASDownloadFailure = false
}

// This test just makes sure using TreatFailureAsDeploymentFailure flag, script is executed as expected.
// The interpretation of the result (Succeeded or Failed, when TreatFailureAsDeploymentFailure is true)
//
//	is done in main.go
func Test_TreatFailureAsDeploymentFailureIsTrue_Fails(t *testing.T) {
	var script = "ech HelloWorld" // ech is an unknown command. Sh returns error and 127 status code
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	// Ensure that the script fails
	executionFailure := errorutil.EnsureClarification(errorutil.CommandExecution_failureExitCode, errors.New("the chipmunks do not like the script"))
	ExecCmdInDir = func(ctx *log.Context, scriptFilePath, workdir string, cfg *handlersettings.HandlerSettings) (error, int) {
		return executionFailure, 127
	}

	metadata := types.NewRCMetadata("extName", 0, constants.DownloadFolder, DataDir)
	err, exitCode := runCmd(log.NewContext(log.NewNopLogger()), dir, "", &handlersettings.HandlerSettings{
		PublicSettings: handlersettings.PublicSettings{Source: &handlersettings.ScriptSource{Script: script}, TreatFailureAsDeploymentFailure: true},
	}, metadata)
	require.NotNil(t, err)
	require.ErrorIs(t, err, executionFailure)
	requireCommandCode(t, errorutil.CommandExecution_failureExitCode, err)
	require.Contains(t, err.Error(), "failed to execute command: the chipmunks do not like the script")
	require.NotEqual(t, constants.ExitCode_Okay, exitCode)
}

// This test just makes sure using TreatFailureAsDeploymentFailure flag, script is executed as expected.
// The interpretation of the result (Succeeded or Failed, when TreatFailureAsDeploymentFailure is true)
//
//	is done in main.go
func Test_TreatFailureAsDeploymentFailureIsTrue_SimpleScriptSucceeds(t *testing.T) {
	var script = "echo HelloWorld" // ech is an unknown command. Sh returns error and 127 status code
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	// Ensure that the script succeeds
	ExecCmdInDir = func(ctx *log.Context, scriptFilePath, workdir string, cfg *handlersettings.HandlerSettings) (error, int) {
		return nil, 0
	}

	metadata := types.NewRCMetadata("extName", 0, constants.DownloadFolder, DataDir)
	err, exitCode := runCmd(log.NewContext(log.NewNopLogger()), dir, "", &handlersettings.HandlerSettings{
		PublicSettings: handlersettings.PublicSettings{Source: &handlersettings.ScriptSource{Script: script}, TreatFailureAsDeploymentFailure: false},
	}, metadata)
	require.Nil(t, err)
	require.Equal(t, constants.ExitCode_Okay, exitCode)
}

func TestPadTo(t *testing.T) {
	tests := []struct {
		name     string
		in       []int
		size     int
		expected []int
	}{
		{
			name:     "Input longer than size",
			in:       []int{1, 2, 3, 4},
			size:     2,
			expected: []int{1, 2},
		},
		{
			name:     "Input equal to size",
			in:       []int{1, 2, 3},
			size:     3,
			expected: []int{1, 2, 3},
		},
		{
			name:     "Input shorter than size",
			in:       []int{1, 2},
			size:     5,
			expected: []int{1, 2, 0, 0, 0},
		},
		{
			name:     "Empty input",
			in:       []int{},
			size:     3,
			expected: []int{0, 0, 0},
		},
		{
			name:     "Size zero",
			in:       []int{1, 2, 3},
			size:     0,
			expected: []int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := padTo(tt.in, tt.size)
			if !reflect.DeepEqual(result, tt.expected) {
				t.Errorf("padTo(%v, %d) = %v; expected %v", tt.in, tt.size, result, tt.expected)
			}
		})
	}
}

func TestSplitVersion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		in       string
		expected []int
	}{
		{
			name:     "simple-3-parts",
			in:       "1.2.3",
			expected: []int{1, 2, 3},
		},
		{
			name:     "single-part",
			in:       "42",
			expected: []int{42},
		},
		{
			name:     "leading-zeros",
			in:       "001.0002.00003",
			expected: []int{1, 2, 3},
		},
		{
			name:     "spaces-around-parts",
			in:       "  1 .  2  .  3  ",
			expected: []int{1, 2, 3},
		},
		{
			name:     "non-numeric-alpha",
			in:       "1.a.3",
			expected: []int{1, 0, 3},
		},
		{
			name:     "non-numeric-mixed",
			in:       "1.2beta.3",
			expected: []int{1, 0, 3},
		},
		{
			name: "empty-string",
			in:   "",
			// strings.Split("", ".") == []string{""} → p=="" → append 0
			expected: []int{0},
		},
		{
			name: "consecutive-dots-empty-components",
			in:   "1..3....5",
			// empty parts become 0
			expected: []int{1, 0, 3, 0, 0, 0, 5},
		},
		{
			name:     "trailing-dot",
			in:       "1.2.",
			expected: []int{1, 2, 0},
		},
		{
			name:     "leading-dot",
			in:       ".2.3",
			expected: []int{0, 2, 3},
		},
		{
			name: "very-large-number",
			in:   "2147483647.0",
			// Note: Go int is platform-dependent; still valid parsing.
			expected: []int{2147483647, 0},
		},
		{
			name:     "zeros-only",
			in:       "0.0.0",
			expected: []int{0, 0, 0},
		},
		{
			name: "whitespace-only-component",
			in:   "1.   .3",
			// TrimSpace makes middle part "", thus 0
			expected: []int{1, 0, 3},
		},
		{
			name:     "unicode-digits-are-not-ASCII-digits",
			in:       "１.2", // Note: first char is full-width '１' (U+FF11) → non-ASCII → 0
			expected: []int{0, 2},
		},
		{
			name: "dash-negative-like",
			in:   "1.-2.3",
			// '-' makes component non-numeric → 0
			expected: []int{1, -2, 3},
		},
		{
			name:     "plus-sign",
			in:       "+1.2",
			expected: []int{1, 2},
		},
		{
			name:     "long-many-parts",
			in:       "1.2.3.4.5.6.7.8.9",
			expected: []int{1, 2, 3, 4, 5, 6, 7, 8, 9},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := splitVersion(tt.in)
			if !reflect.DeepEqual(got, tt.expected) {
				t.Fatalf("splitVersion(%q) = %v, want %v", tt.in, got, tt.expected)
			}
		})
	}
}

func TestCompareVersions(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		a        string
		b        string
		expected int
	}{
		{
			name:     "equal-simple",
			a:        "1.2.3",
			b:        "1.2.3",
			expected: 0,
		},
		{
			name:     "equal-with-extra-zeros",
			a:        "1.2.3.0",
			b:        "1.2.3",
			expected: 0,
		},
		{
			name:     "a-greater-last-segment",
			a:        "1.2.3.4",
			b:        "1.2.3.3",
			expected: 1,
		},
		{
			name:     "b-greater-last-segment",
			a:        "1.2.3.3",
			b:        "1.2.3.4",
			expected: -1,
		},
		{
			name:     "a-greater-first-segment",
			a:        "2.0.0",
			b:        "1.9.9",
			expected: 1,
		},
		{
			name:     "b-greater-first-segment",
			a:        "1.9.9",
			b:        "2.0.0",
			expected: -1,
		},
		{
			name:     "normalize-length-a-shorter",
			a:        "1.2",
			b:        "1.2.0.1",
			expected: -1,
		},
		{
			name:     "normalize-length-b-shorter",
			a:        "1.2.0.1",
			b:        "1.2",
			expected: 1,
		},
		{
			name:     "leading-zeros-equal",
			a:        "01.002.0003",
			b:        "1.2.3",
			expected: 0,
		},
		{
			name:     "non-numeric-in-a",
			a:        "1.alpha.3",
			b:        "1.0.3",
			expected: 0, // alpha → 0
		},
		{
			name:     "non-numeric-in-b",
			a:        "1.2.3",
			b:        "1.beta.3",
			expected: 1, // beta → 0, so a > b
		},
		{
			name:     "empty-strings",
			a:        "",
			b:        "",
			expected: 0,
		},
		{
			name:     "empty-vs-non-empty",
			a:        "",
			b:        "0.0.0.1",
			expected: -1,
		},
		{
			name:     "longer-than-4-segments-ignored-after-4",
			a:        "1.2.3.4.999",
			b:        "1.2.3.4.0",
			expected: 0, // only first 4 segments matter
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := compareVersions(tt.a, tt.b)
			if got != tt.expected {
				t.Fatalf("compareVersions(%q, %q) = %d, want %d", tt.a, tt.b, got, tt.expected)
			}
		})
	}
}

func Test_determineUpgradeVersionDirectories_Upgrade_PathContainsToVersion(t *testing.T) {
	/*
	   Upgrade: updatingFrom != toVersion
	   Path contains the toVersion -> replace toVersion with fromVersion for the "from" dir
	*/
	to := "2.5.0"
	from := "2.4.3"
	curr := "2.5.0" // current extension version value (doesn't affect upgrade/downgrade decision)
	dir := "/var/lib/waagent/My.Ext/" + to + "/"

	setEnvs(t, to, curr, from, dir)

	tempDir, _ := os.MkdirTemp("", "upgradetoversion")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	fromDir, toDir, gotFromVersion := determineUpgradeVersionDirectories(ctx, events)

	require.Equal(t, from, gotFromVersion, "upgradeFromVersion should be updating-from value on upgrade")
	require.Equal(t, dir, toDir, "when path contains toVersion, toDir is the given path")

	expectedFromDir := strings.ReplaceAll(dir, to, from)
	require.Equal(t, expectedFromDir, fromDir)
}

func Test_determineUpgradeVersionDirectories_Upgrade_PathContainsFromVersion(t *testing.T) {
	/*
	   Upgrade: updatingFrom != toVersion
	   Path contains the fromVersion -> replace fromVersion with toVersion for the "to" dir
	*/
	to := "3.0.1"
	from := "2.9.9"
	curr := "3.0.1"
	dir := "/opt/exts/My.Ext/" + from + "/bin"

	setEnvs(t, to, curr, from, dir)

	tempDir, _ := os.MkdirTemp("", "upgradefromversion")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	fromDir, toDir, gotFromVersion := determineUpgradeVersionDirectories(ctx, events)

	require.Equal(t, from, gotFromVersion)
	require.Equal(t, dir, fromDir, "when path does NOT contain toVersion, fromDir is the given path")

	expectedToDir := strings.ReplaceAll(dir, from, to)
	require.Equal(t, expectedToDir, toDir)
}

func Test_determineUpgradeVersionDirectories_Downgrade_PathContainsToVersion(t *testing.T) {
	/*
	   Downgrade: updatingFrom == toVersion
	   upgradeFromVersion becomes extensionVersionValue (curr)
	   Path contains toVersion -> replace toVersion with fromVersion (curr) for the "from" dir
	*/
	to := "2.1.0"
	curr := "2.3.0" // extensionVersionValue
	fromUpdating := to
	dir := "C:\\Packages\\Plugins\\My.Ext\\" + to + "\\"

	setEnvs(t, to, curr, fromUpdating, dir)

	tempDir, _ := os.MkdirTemp("", "downgradetoversion")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	fromDir, toDir, gotFromVersion := determineUpgradeVersionDirectories(ctx, events)

	require.Equal(t, curr, gotFromVersion, "on downgrade, fromVersion becomes the current extension version")
	require.Equal(t, dir, toDir)

	expectedFromDir := strings.ReplaceAll(dir, to, curr)
	require.Equal(t, expectedFromDir, fromDir)
}

func Test_determineUpgradeVersionDirectories_Downgrade_PathContainsFromVersion(t *testing.T) {
	/*
	   Downgrade: updatingFrom == toVersion
	   Path contains the computed fromVersion (curr), so toDir is replacement of fromVersion->toVersion
	*/
	to := "1.7.0"
	curr := "1.7.5"
	fromUpdating := to
	dir := "/extensions/handler/" + curr + "/"

	setEnvs(t, to, curr, fromUpdating, dir)

	tempDir, _ := os.MkdirTemp("", "downgradefromversion")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	fromDir, toDir, gotFromVersion := determineUpgradeVersionDirectories(ctx, events)

	require.Equal(t, curr, gotFromVersion)
	require.Equal(t, dir, fromDir)

	expectedToDir := strings.ReplaceAll(dir, curr, to)
	require.Equal(t, expectedToDir, toDir)
}

func Test_rehydrateMrSeqFiles_OpenStatusDirFails(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "OpenStatusDirFails")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := t.TempDir() // does not contain the status subdir
	to := t.TempDir()

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.NotNil(t, err, "expected error when opening missing status dir")
	requireCommandCode(t, errorutil.Os_FailedToOpenRehydrationStatusDirectory, err)
	require.True(t, strings.Contains(err.Error(), "Failed to open status directory"), "unexpected error message: %s", err.Error())
}

func Test_rehydrateMrSeqFiles_ReadDirFails(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "ReadDirFails")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	// Create a *file* at "<from>/status" so os.Open succeeds but ReadDir fails.
	statusPath := filepath.Join(from, constants.StatusFileDirectory)
	require.NoError(t, os.WriteFile(statusPath, []byte("not a directory"), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.NotNil(t, err, "expected error when ReadDir fails")
	requireCommandCode(t, errorutil.Os_FailedToReadRehydrationStatusDirectory, err)
	require.True(t, strings.Contains(err.Error(), "could not read directory entries"), "unexpected error message: %s", err.Error())
}

func Test_rehydrateMrSeqFiles_IgnoresInvalidStatusFilename(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "IgnoresInvalidStatusFilename")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	// Proper status directory
	require.NoError(t, os.MkdirAll(filepath.Join(from, constants.StatusFileDirectory), 0o755))

	// Invalid filename (only two parts, missing seqNo). Should be ignored.
	invalid := filepath.Join(from, constants.StatusFileDirectory, "alpha"+constants.StatusFileExtension)
	require.NoError(t, os.WriteFile(invalid, []byte(""), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.Nil(t, err, "unexpected error: %v", err)

	// No mrseq should be created for invalid filenames.
	_, err = os.Stat(filepath.Join(to, "alpha"+constants.MrSeqFileExtension))
	require.True(t, os.IsNotExist(err), "alpha%s should not have been created", constants.MrSeqFileExtension)
}

func Test_rehydrateMrSeqFiles_RehydrateMissingMrseq(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "RehydrateMissingMrseq")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	statusDir := filepath.Join(from, constants.StatusFileDirectory)
	if err := os.MkdirAll(statusDir, 0o755); err != nil {
		t.Fatalf("mkdir status: %v", err)
	}

	// alpha.5.status → should create to/alpha.mrseq with "5"
	alphaStatus := filepath.Join(statusDir, "alpha.5"+constants.StatusFileExtension)
	require.NoError(t, os.WriteFile(alphaStatus, []byte(""), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.Nil(t, err, "unexpected error: %v", err)

	mrseqPath := filepath.Join(to, "alpha"+constants.MrSeqFileExtension)
	got := mustReadFile(t, mrseqPath)
	require.Equal(t, "5", got, "mrseq content = %q, want %q", got, "5")
}

func Test_rehydrateMrSeqFiles_UpdateExistingMrseqWhenHigherSeqFound(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "UpdateExistingMrseqWhenHigherSeqFound")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	statusDir := filepath.Join(from, constants.StatusFileDirectory)
	require.NoError(t, os.MkdirAll(statusDir, 0o755))

	// Existing mrseq=3
	mrseqPath := filepath.Join(to, "alpha"+constants.MrSeqFileExtension)
	require.NoError(t, os.WriteFile(mrseqPath, []byte("3"), 0o600))

	// Status reports seq=5 → should overwrite to "5"
	alphaStatus := filepath.Join(statusDir, "alpha.5"+constants.StatusFileExtension)
	require.NoError(t, os.WriteFile(alphaStatus, []byte(""), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.Nil(t, err, "unexpected error: %v", err)

	got := mustReadFile(t, mrseqPath)
	require.Equal(t, "5", got, "mrseq content = %q, want %q", got, "5")
}

func Test_rehydrateMrSeqFiles_NoUpdateWhenExistingIsHigher(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "NoUpdateWhenExistingIsHigher")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	statusDir := filepath.Join(from, constants.StatusFileDirectory)
	require.NoError(t, os.MkdirAll(statusDir, 0o755))

	// Existing mrseq=7
	mrseqPath := filepath.Join(to, "alpha "+constants.MrSeqFileExtension)
	require.NoError(t, os.WriteFile(mrseqPath, []byte("7"), 0o600))

	// Status reports seq=5 → should NOT overwrite
	alphaStatus := filepath.Join(statusDir, "alpha.5"+constants.StatusFileExtension)
	require.NoError(t, os.WriteFile(alphaStatus, []byte(""), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.Nil(t, err, "unexpected error: %v", err)

	got := mustReadFile(t, mrseqPath)
	require.Equal(t, "7", got, "mrseq content = %q, want %q", got, "7")
}

func Test_rehydrateMrSeqFiles_MultipleStatusFiles_TakesMax(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "TakesMax")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	statusDir := filepath.Join(from, constants.StatusFileDirectory)
	require.NoError(t, os.MkdirAll(statusDir, 0o755))

	// Both alpha.3.status and alpha.7.status — final mrseq should be "7"
	for _, seq := range []int{3, 7} {
		p := filepath.Join(statusDir, "alpha."+strconv.Itoa(seq)+constants.StatusFileExtension)
		require.NoError(t, os.WriteFile(p, []byte(""), 0o600))
	}

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.Nil(t, err, "unexpected error: %v", err)

	got := mustReadFile(t, filepath.Join(to, "alpha"+constants.MrSeqFileExtension))
	require.Equal(t, "7", got, "mrseq content = %q, want %q", got, "7")
}

func Test_rehydrateMrSeqFiles_ReadExistingMrseqFails(t *testing.T) {
	tempDir, _ := os.MkdirTemp("", "ReadExistingMrseqFails")
	defer os.RemoveAll(tempDir)
	handlerEnvironment := handlerenv.HandlerEnvironment{
		EventsFolder: tempDir,
	}

	ctx := log.NewContext(log.NewNopLogger())
	extensionLogger := logging.New(nil)
	events := extensionevents.New(extensionLogger, &handlerEnvironment)

	from := filepath.Join(tempDir, "from")
	require.NoError(t, os.Mkdir(from, 0o755))
	to := filepath.Join(tempDir, "to")
	require.NoError(t, os.Mkdir(to, 0o755))

	statusDir := filepath.Join(from, constants.StatusFileDirectory)
	require.NoError(t, os.MkdirAll(statusDir, 0o755))

	// Make a directory at the mrseq path so ReadFile fails
	mrseqPath := filepath.Join(to, "alpha"+constants.MrSeqFileExtension)
	require.NoError(t, os.MkdirAll(mrseqPath, 0o755))

	// Now create a status that would try to read/compare
	alphaStatus := filepath.Join(statusDir, "alpha.5"+constants.StatusFileExtension)
	require.NoError(t, os.WriteFile(alphaStatus, []byte(""), 0o600))

	err := rehydrateMrSeqFilesForProblematicUpgrades(ctx, from, to, events)
	require.NotNil(t, err, "expected error due to unreadable mrseq")
	requireCommandCode(t, errorutil.Os_FailedToReadRehydrationSequenceFile, err)
	require.True(t, strings.Contains(err.Error(), "Could not read file"), "Unexpected error: %v", err.Error())
}

// setEnvs is a helper to seed the env for each scenario.
func setEnvs(t *testing.T, to, curr, from, dir string) {
	t.Helper()
	t.Setenv(constants.VersionEnvName, to)
	t.Setenv(constants.ExtensionVersionEnvName, curr)
	t.Setenv(constants.ExtensionVersionUpdatingFromEnvName, from)
	t.Setenv(constants.ExtensionPathEnvName, dir)
}

func mustReadFile(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(b)
}

// Test_downloadScript_BlockedByAllowlist verifies that downloadScript returns an error
// when the policy allows downloaded scripts (alloweddownloaded) but the script's
// SHA256 hash is not in the DownloadedScriptsAllowlist.
func Test_downloadScript_BlockedByAllowlist(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	scriptContent := []byte("#!/bin/bash\necho hello\n")
	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts: "alloweddownloaded",
		// A mismatch hash
		DownloadedScriptsAllowlist: []string{"0000000000000000000000000000000000000000000000000000000000000000"},
	}

	_, err = downloadScript(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/script.sh"},
			},
		},
		policy,
	)
	require.Error(t, err)
	requireCommandCode(t, errorutil.ExtensionPolicySettings_downloadedScriptNotAllowed, err)
	require.Contains(t, err.Error(), "blocked by policy")
	require.Contains(t, err.Error(), "item is not in the allowlist")
}

// Test_downloadScript_AllowedByAllowlist verifies that downloadScript succeeds
// when the policy allows downloaded scripts and the script's SHA256 hash IS
// present in the DownloadedScriptsAllowlist.
func Test_downloadScript_AllowedByAllowlist(t *testing.T) {
	dir, err := os.MkdirTemp("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	// Content uses Unix LF only and has no BOM, so PostProcessFile leaves bytes
	// unchanged, making the pre-computed hash match the on-disk file hash.
	scriptContent := []byte("#!/bin/bash\necho hello\n")
	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	// Compute the SHA256 hash that ValidateFileHashInAllowlist will compare against.
	correctHash := hash_bytes_256(scriptContent)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{correctHash},
	}

	_, err = downloadScript(log.NewContext(log.NewNopLogger()),
		dir,
		&handlersettings.HandlerSettings{
			PublicSettings: handlersettings.PublicSettings{
				Source: &handlersettings.ScriptSource{ScriptURI: srv.URL + "/script.sh"},
			},
		},
		policy,
	)
	require.NoError(t, err)
}

func setupPolicyE2E(t *testing.T, dataDir, extName string, seqNum int, scriptURIOrContent string, treatFailureAsDeploymentFailure bool, outputBlobURI string, errorBlobURI string, policy *extensionpolicysettingsrc.RCv2ExtensionPolicySettings,
	scriptType handlersettings.ScriptType) types.HandlerEnvironment {
	t.Helper()
	configFolder := create_folder(t, dataDir, "config")
	statusFolder := create_folder(t, dataDir, constants.StatusFileDirectory)
	eventsFolder := create_folder(t, dataDir, constants.ExtensionEventsDirectory)

	fakeEnv := types.HandlerEnvironment{}
	update_handler_env(&fakeEnv, statusFolder, configFolder, eventsFolder)

	writePolicyScriptSettings(t, configFolder, extName, seqNum, scriptURIOrContent, treatFailureAsDeploymentFailure, outputBlobURI, errorBlobURI, scriptType)

	// Write the real policy file that will be parsed in enable()
	policyBytes, err := json.Marshal(policy)
	require.Nil(t, err, "could not marshal policy settings")
	err = os.WriteFile(filepath.Join(configFolder, constants.PolicyFileName), policyBytes, 0600)
	require.Nil(t, err, "could not write policy settings file")

	return fakeEnv
}

func writePolicyScriptSettings(t *testing.T, configFolder, extName string, seqNum int, scriptURIOrContent string, treatFailureAsDeploymentFailure bool, outputBlobURI string, errorBlobURI string, scriptType handlersettings.ScriptType) {
	t.Helper()
	source := map[string]interface{}{"scriptType": string(scriptType)}
	switch scriptType {
	case handlersettings.InlineScript:
		source["script"] = scriptURIOrContent
	case handlersettings.DownloadedScript, handlersettings.GalleryScript:
		source["scriptUri"] = scriptURIOrContent
	default:
		t.Fatalf("unsupported policy test script type: %q", scriptType)
	}
	settingsCommon := settings.SettingsCommon{
		ExtensionName: &extName,
		PublicSettings: map[string]interface{}{
			"source":                          source,
			"OutputBlobURI":                   outputBlobURI,
			"ErrorBlobURI":                    errorBlobURI,
			"treatFailureAsDeploymentFailure": treatFailureAsDeploymentFailure,
		},
	}

	handlerSettings := handlersettings.HandlerSettingsFile{
		RuntimeSettings: []handlersettings.RunTimeSettingsFile{
			{HandlerSettings: settingsCommon},
		},
	}
	settingsFilePath := filepath.Join(configFolder, extName+"."+strconv.Itoa(seqNum)+".settings")
	file, err := os.Create(settingsFilePath)
	require.Nil(t, err, "could not create settings file")
	err = json.NewEncoder(file).Encode(handlerSettings)
	require.Nil(t, err, "could not serialize settings file")
	require.Nil(t, file.Close(), "could not close settings file")
}

func hash_bytes_256(b []byte) string {
	h := sha256.New()
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

func make_server_with_content(content []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write(content)
	}))
}

func readStatusReport(t *testing.T, env types.HandlerEnvironment, extName string, seqNum int) types.StatusReport {
	t.Helper()
	statusPath := filepath.Join(env.HandlerEnvironment.StatusFolder,
		extName+"."+strconv.Itoa(seqNum)+constants.StatusFileExtension)
	require.FileExists(t, statusPath)

	content, err := os.ReadFile(statusPath)
	require.Nil(t, err)

	var report types.StatusReport
	require.Nil(t, json.Unmarshal(content, &report))
	return report
}

func Test_enable_e2e_extension_policy_settings_pass(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "happyPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")
	correctHash := hash_bytes_256(scriptContent)

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{correctHash},
	}
	// Policy will be marshaled and written to a file in the config folder.
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", false, "", "", policy, handlersettings.DownloadedScript)

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.Nil(t, err, "enable command should succeed")
	require.True(t, scriptWasExecuted, "allowed script should be executed")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")

	// Instance view is reported as the string value of "message", so it's easier to check for expected substrings.
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Succeeded\",\"executionMessage\":\"Execution completed"), "execution message should indicate success")
}

func Test_enable_e2e_extension_policy_settingsunset_inlinescript_pass(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "happyPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{}
	// Policy will be marshaled and written to a file in the config folder.
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, string(scriptContent), false, "", "", policy, handlersettings.InlineScript)

	originalRunCmd := RunCmd
	t.Cleanup(func() { RunCmd = originalRunCmd })
	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.Nil(t, err, "enable command should succeed")
	require.True(t, scriptWasExecuted, "inline script should be executed")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")

	// Instance view is reported as the string value of "message", so it's easier to check for expected substrings.
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Succeeded\",\"executionMessage\":\"Execution completed"), "execution message should indicate success")
}

func Test_enable_e2e_extension_policy_settings_gallery_script_pass(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "happyPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded, gallery",
		DownloadedScriptsAllowlist: []string{"not-a-hash"},
	}
	// Policy will be marshaled and written to a file in the config folder.
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", false, "", "", policy, handlersettings.GalleryScript)

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.Nil(t, err, "enable command should succeed")
	require.True(t, scriptWasExecuted, "allowed script should be executed")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")

	// Instance view is reported as the string value of "message", so it's easier to check for expected substrings.
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Succeeded\",\"executionMessage\":\"Execution completed"), "execution message should indicate success")
}

func Test_enable_e2e_extension_policy_settings_block_statussuccess(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "happyPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{"000000000000"},
	}
	// Policy will be marshaled and written to a file in the config folder.
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", false, "", "", policy, handlersettings.GalleryScript)

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.NoError(t, err, "policy rejection must not fail the handler when deployment failure is disabled")
	require.False(t, scriptWasExecuted, "disallowed script should not be executed")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	requireStatusClarification(t, errorutil.ExtensionPolicySettings_galleryScriptNotAllowed, report)
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Failed\",\"executionMessage\":\"Execution failed"), "execution message should indicate failure")
}

// This test sets treatFailureAsDeploymentFailure to true, so failure to execute the script is reflected as a
// failed status.
func Test_enable_e2e_extension_policy_settings_block_statusfail(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "happyPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{"000000000000"},
	}
	// treatFailureAsDeploymentFailure set to true
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", true, "", "", policy, handlersettings.GalleryScript)

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.NoError(t, err, "policy rejection must remain in the status report, not the handler return")
	require.False(t, scriptWasExecuted, "disallowed script should not be executed")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	requireStatusClarification(t, errorutil.ExtensionPolicySettings_galleryScriptNotAllowed, report)
	require.Equal(t, types.StatusError, report[0].Status.Status, "status report should indicate failure")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Failed\",\"executionMessage\":\"Execution failed"), "execution message should indicate failure")
}

// This test verifies that an invalid policy file does not block execution,
// and the extension proceeds with no policy applied.
func Test_enable_e2e_extension_policy_settings_corrupt_policy_continues(t *testing.T) {
	// Two primary scenarios for corrupt policy: empty file and invalid JSON.
	corruptPolicies := map[string][]byte{
		"empty file":   {},
		"invalid json": []byte("{ this is not valid json"),
	}

	for name, corruptContent := range corruptPolicies {
		t.Run(name, func(t *testing.T) {
			ctx := log.NewContext(log.NewNopLogger())
			extName, seqNum := "corruptPolicyRun", 0
			scriptContent := []byte("#!/bin/bash\necho hello\n")

			srv := make_server_with_content(scriptContent)
			defer srv.Close()

			dataDir, err := os.MkdirTemp("", "policy-corrupt")
			require.Nil(t, err)
			defer os.RemoveAll(dataDir)

			// Create a valid environment first, then overwrite the policy file with corrupt content.
			policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
				LimitScripts: "alloweddownloaded",
			}
			fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", false, "", "", policy, handlersettings.DownloadedScript)

			// Corrupt the policy file so that loading/parsing it fails.
			policyFilePath := filepath.Join(fakeEnv.HandlerEnvironment.ConfigFolder, constants.PolicyFileName)
			require.Nil(t, os.WriteFile(policyFilePath, corruptContent, 0600), "could not write corrupt policy file")

			scriptWasExecuted := false
			RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
				scriptWasExecuted = true
				return nil, 0
			}

			err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
			require.Nil(t, err, "enable command should succeed despite corrupt policy")
			require.True(t, scriptWasExecuted, "script should still be executed when policy is corrupt")

			report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
			require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")
			require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Succeeded\",\"executionMessage\":\"Execution completed"), "execution message should indicate success")
		})
	}
}

func Test_enable_e2e_extension_policy_settings_block_statussuccess_disableOutputBlobs(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName, seqNum := "badPolicyRun", 0
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-pass")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{"000000000000"},
		DisableOutputBlobs:         true,
	}
	// Policy will be marshaled and written to a file in the config folder.
	fakeEnv := setupPolicyE2E(t, dataDir, extName, seqNum, srv.URL+"/script.sh", false, "https://example.com/outputBlob", "", policy, handlersettings.DownloadedScript)

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, seqNum, constants.DownloadFolder, dataDir)
	require.NoError(t, err, "policy rejection must not fail the handler when deployment failure is disabled")
	require.False(t, scriptWasExecuted, "script should not be executed because output blobs are disabled")

	report := readStatusReport(t, fakeEnv, extName, seqNum) // verify status report exists and is valid
	requireStatusClarification(t, errorutil.ExtensionPolicySettings_outputBlobsNotAllowed, report)
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Failed\",\"executionMessage\":\"Execution failed"), "execution message should indicate failure")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "output blobs are disabled in policy, but settings specify"), "execution message should indicate failure")

}

// Test_enable_e2e_runtimePolicyFile_deletedAfterExecution_thenRunsWithoutPolicy verifies the
// lifecycle of the runtime policy file that is probed for during enable():
//  1. When a restrictive policy is present it is honored (a non-allowlisted script is blocked),
//     proving scripts aren't simply always allowed.
//  2. After execution, the runtime policy file is deleted by cleanup.
//  3. A subsequent enablement with no policy file present does not crash and runs the same script
//     successfully because no policy restriction applies.
func Test_enable_e2e_runtimePolicyFile_deletedAfterExecution_thenRunsWithoutPolicy(t *testing.T) {
	ctx := log.NewContext(log.NewNopLogger())
	extName := "policyLifecycleRun"
	scriptContent := []byte("#!/bin/bash\necho hello\n")

	srv := make_server_with_content(scriptContent)
	defer srv.Close()

	dataDir, err := os.MkdirTemp("", "policy-lifecycle")
	require.Nil(t, err)
	defer os.RemoveAll(dataDir)

	// Phase 1: a restrictive policy whose allowlist does NOT contain the script's hash, so the
	// script must be blocked. This ensures we are not in an "everything is allowed" scenario.
	blockedSeqNum := 0
	policy := &extensionpolicysettingsrc.RCv2ExtensionPolicySettings{
		LimitScripts:               "alloweddownloaded",
		DownloadedScriptsAllowlist: []string{"000000000000"},
	}
	fakeEnv := setupPolicyE2E(t, dataDir, extName, blockedSeqNum, srv.URL+"/script.sh", false, "", "", policy, handlersettings.DownloadedScript)

	policyFilePath := filepath.Join(fakeEnv.HandlerEnvironment.ConfigFolder, constants.PolicyFileName)
	require.FileExists(t, policyFilePath, "runtime policy file should exist before execution")

	scriptWasExecuted := false
	RunCmd = func(ctx *log.Context, dir, scriptFilePath string, cfg *handlersettings.HandlerSettings, metadata types.RCMetadata) (error, int) {
		scriptWasExecuted = true
		return nil, 0
	}

	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, blockedSeqNum, constants.DownloadFolder, dataDir)
	require.NoError(t, err, "policy rejection must not fail the handler when deployment failure is disabled")
	require.False(t, scriptWasExecuted, "non-allowlisted script must be blocked by policy")

	report := readStatusReport(t, fakeEnv, extName, blockedSeqNum)
	requireStatusClarification(t, errorutil.ExtensionPolicySettings_downloadedScriptNotAllowed, report)
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Failed\",\"executionMessage\":\"Execution failed"), "blocked script should report failed execution")

	// The runtime policy file should have been deleted by cleanup after execution.
	require.NoFileExists(t, policyFilePath, "runtime policy file should be deleted after execution")

	// Phase 2: with no policy file present, the same script should run successfully. This also
	// exercises cleanup deleting a policy file that does not exist (it must not crash).
	allowedSeqNum := 1
	writePolicyScriptSettings(t, fakeEnv.HandlerEnvironment.ConfigFolder, extName, allowedSeqNum, srv.URL+"/script.sh", false, "", "", handlersettings.DownloadedScript)

	scriptWasExecuted = false
	err = commandProcessor.ProcessHandlerCommandWithDetails(ctx, CmdEnable, fakeEnv, extName, allowedSeqNum, constants.DownloadFolder, dataDir)
	require.Nil(t, err, "enable command should succeed with no policy applied")
	require.True(t, scriptWasExecuted, "script should run successfully when no policy restriction is present")

	report = readStatusReport(t, fakeEnv, extName, allowedSeqNum)
	require.Equal(t, types.StatusSuccess, report[0].Status.Status, "status report should indicate success")
	require.True(t, strings.Contains(report[0].Status.FormattedMessage.Message, "executionState\":\"Succeeded\",\"executionMessage\":\"Execution completed"), "script should have executed successfully")
	require.NoFileExists(t, policyFilePath, "no runtime policy file should exist and cleanup must not crash")
}
