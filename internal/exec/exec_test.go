package exec

import (
	"bytes"
	"errors"
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"

	"github.com/Azure/run-command-handler-linux/internal/constants"
	"github.com/Azure/run-command-handler-linux/internal/handlersettings"
	"github.com/Azure/run-command-handler-linux/pkg/errorutil"
	"github.com/go-kit/kit/log"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

var (
	testHandlerSettings handlersettings.HandlerSettings = handlersettings.HandlerSettings{PublicSettings: handlersettings.PublicSettings{}, ProtectedSettings: handlersettings.ProtectedSettings{}}
	testContext                                         = log.NewContext(log.NewNopLogger())
)

func requireExecCode(t *testing.T, err error, want int) {
	t.Helper()
	code, ok := errorutil.FindClarification(err)
	require.True(t, ok, "expected classified error: %v", err)
	require.Equal(t, want, code)
}

func TestExec_success(t *testing.T) {
	v := new(mockFile)
	ec, err := Exec(testContext, "date", "/", v, v, &testHandlerSettings)
	require.Nil(t, err, "err: %v -- out: %s", err, v.b.Bytes())
	require.EqualValues(t, 0, ec)
}

func TestExec_success_redirectsStdStreams_closesFds(t *testing.T) {
	o, e := new(mockFile), new(mockFile)
	require.False(t, o.closed, "stdout open")
	require.False(t, e.closed, "stderr open")

	_, err := Exec(testContext, "/bin/echo 'I am stdout!'>&1; /bin/echo 'I am stderr!'>&2", "/", o, e, &testHandlerSettings)
	require.Nil(t, err, "err: %v -- stderr: %s", err, e.b.Bytes())
	require.Equal(t, "I am stdout!\n", string(o.b.Bytes()))
	require.Equal(t, "I am stderr!\n", string(e.b.Bytes()))
	require.True(t, o.closed, "stdout closed")
	require.True(t, e.closed, "stderr closed")
}

func TestExec_failure_exitError(t *testing.T) {
	ec, err := Exec(testContext, "exit 12", "/", new(mockFile), new(mockFile), &testHandlerSettings)
	require.NotNil(t, err)
	require.EqualError(t, err, "command terminated with exit status=12") // error is customized
	requireExecCode(t, err, errorutil.CommandExecution_failureExitCode)
	require.EqualValues(t, 12, ec)
}

func TestExec_failure_timeout(t *testing.T) {
	testHandlerSettings.PublicSettings.TimeoutInSeconds = 1
	ec, err := Exec(testContext, "sleep 20", "/", new(mockFile), new(mockFile), &testHandlerSettings)
	testHandlerSettings.PublicSettings.TimeoutInSeconds = 0
	require.NotNil(t, err)
	require.EqualError(t, err, "command terminated with exit status=-1") // error is customized
	requireExecCode(t, err, errorutil.CommandExecution_interruptedByVmShutdown)
	require.EqualValues(t, -1, ec)
}

func TestCreateRunAsScriptFile_replacesExistingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "script.sh")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0600))

	file, err := createRunAsScriptFile(path)
	require.NoError(t, err)
	_, err = file.Write([]byte("new"))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "new", string(contents))
}

func TestCreateRunAsScriptFile_doesNotFollowExistingSymlink(t *testing.T) {
	dir := t.TempDir()
	targetPath := filepath.Join(dir, "target")
	scriptPath := filepath.Join(dir, "script.sh")
	require.NoError(t, os.WriteFile(targetPath, []byte("protected"), 0600))
	require.NoError(t, os.Symlink(targetPath, scriptPath))

	file, err := createRunAsScriptFile(scriptPath)
	require.NoError(t, err)
	_, err = file.Write([]byte("script"))
	require.NoError(t, err)
	require.NoError(t, file.Close())

	targetContents, err := os.ReadFile(targetPath)
	require.NoError(t, err)
	require.Equal(t, "protected", string(targetContents))
	scriptInfo, err := os.Lstat(scriptPath)
	require.NoError(t, err)
	require.Zero(t, scriptInfo.Mode()&os.ModeSymlink)
}

func TestMkdirAllNoSymlinks_createsDirectories(t *testing.T) {
	root := t.TempDir()
	path := root + "//parent/./child/"
	require.NoError(t, makeScriptDirectory(path, 0750))

	for _, directory := range []string{filepath.Join(root, "parent"), filepath.Join(root, "parent", "child")} {
		info, err := os.Stat(directory)
		require.NoError(t, err)
		require.True(t, info.IsDir())
		require.Zero(t, info.Mode().Perm()&^os.FileMode(0750))

		require.NoError(t, makeScriptDirectory(directory, 0700))
		after, err := os.Stat(directory)
		require.NoError(t, err)
		require.Equal(t, info.Mode().Perm(), after.Mode().Perm())
	}

	require.NoError(t, makeScriptDirectory("/", 0700))
}

func TestMkdirAllNoSymlinks_rejectsSymlinks(t *testing.T) {
	for _, test := range []struct {
		name         string
		intermediate bool
		dangling     bool
	}{
		{name: "final"},
		{name: "intermediate", intermediate: true},
		{name: "dangling-final", dangling: true},
		{name: "dangling-intermediate", intermediate: true, dangling: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "target")
			if !test.dangling {
				require.NoError(t, os.Mkdir(target, 0755))
			}
			link := filepath.Join(root, "link")
			require.NoError(t, os.Symlink(target, link))
			path := link
			if test.intermediate {
				path += "/child/grandchild"
			}

			err := makeScriptDirectory(path, 0755)
			require.ErrorIs(t, err, unix.ELOOP)
			requireExecCode(t, err, errorutil.Os_FailedToOpenRunAsDirectoryComponent)
			info, err := os.Lstat(link)
			require.NoError(t, err)
			require.NotZero(t, info.Mode()&os.ModeSymlink)
			if test.dangling {
				_, err := os.Stat(target)
				require.ErrorIs(t, err, os.ErrNotExist)
			} else {
				entries, err := os.ReadDir(target)
				require.NoError(t, err)
				require.Empty(t, entries)
			}
		})
	}
}

func TestMkdirAllNoSymlinks_rejectsIntermediateSymlinkToExistingDirectory(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	child := filepath.Join(target, "child")
	require.NoError(t, os.MkdirAll(child, 0755))
	parent := filepath.Join(root, "parent")
	require.NoError(t, os.Mkdir(parent, 0755))
	link := filepath.Join(parent, "link")
	require.NoError(t, os.Symlink(target, link))

	for _, suffix := range []string{"child", filepath.Join("child", "grandchild")} {
		t.Run(suffix, func(t *testing.T) {
			path := filepath.Join(link, suffix)
			err := makeScriptDirectory(path, 0755)
			require.ErrorIs(t, err, unix.ELOOP)
			requireExecCode(t, err, errorutil.Os_FailedToOpenRunAsDirectoryComponent)

			entries, err := os.ReadDir(child)
			require.NoError(t, err)
			require.Empty(t, entries, "directory creation must not modify the symlink target")
			info, err := os.Lstat(link)
			require.NoError(t, err)
			require.NotZero(t, info.Mode()&os.ModeSymlink)
		})
	}
}

func TestMkdirAllNoSymlinks_rejectsFiles(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(path, []byte("unchanged"), 0600))

	for _, directory := range []string{path, path + "/child"} {
		err := makeScriptDirectory(directory, 0755)
		require.ErrorIs(t, err, unix.ENOTDIR)
		requireExecCode(t, err, errorutil.Os_FailedToOpenRunAsDirectoryComponent)
	}
	contents, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(contents))
}

func TestMkdirAllNoSymlinks_rejectsInvalidPaths(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		path string
		code int
	}{
		{"", errorutil.RunAsDirectoryPathNotAbsolute},
		{"relative/path", errorutil.RunAsDirectoryPathNotAbsolute},
		{root + "/new/../child", errorutil.RunAsDirectoryParentTraversal},
	} {
		err := makeScriptDirectory(test.path, 0755)
		require.Error(t, err)
		requireExecCode(t, err, test.code)
	}
	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestMkdirAllNoSymlinks_concurrentCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "parent", "child", "grandchild")
	const workers = 16
	start := make(chan struct{})
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			<-start
			results <- makeScriptDirectory(path, 0755)
		}()
	}
	close(start)
	for i := 0; i < workers; i++ {
		require.NoError(t, <-results)
	}
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

// func TestExec_runasuser(t *testing.T) {
// 	if os.Geteuid() != 0 {
// 		fmt.Println("SKIP: Should be run under root. Use sudo.")
// 		return
// 	}

// 	o, e := new(mockFile), new(mockFile)
// 	testHandlerSettings.publicSettings.RunAsUser = "runcommand"
// 	exitCode, err := Exec(testContext, "whoami", "/", o, e, &testHandlerSettings)
// 	testHandlerSettings.publicSettings.RunAsUser = ""
// 	require.Nil(t, err)
// 	require.EqualValues(t, 0, exitCode)
// 	require.Equal(t, "runcommand\n", string(o.b.Bytes()))
// }

func TestExec_SetEnvironmentVariables(t *testing.T) {
	cfg := handlersettings.HandlerSettings{
		PublicSettings: handlersettings.PublicSettings{
			Parameters: []handlersettings.ParameterDefinition{
				{Name: "Variable1", Value: "value1"},
				{Name: "", Value: "arg1"},
			},
		},
		ProtectedSettings: handlersettings.ProtectedSettings{
			ProtectedParameters: []handlersettings.ParameterDefinition{
				{Name: "Variable2", Value: "value2"},
				{Name: "", Value: "arg2"},
			},
		},
	}
	commandArgs, err := SetEnvironmentVariables(&cfg)
	require.Nil(t, err)
	require.Equal(t, commandArgs, " arg1 arg2")
	require.Equal(t, "value1", os.Getenv("Variable1"))
	require.Equal(t, "value2", os.Getenv("Variable2"))
}

func TestExec_failure_genericError(t *testing.T) {
	_, err := Exec(testContext, "date", "/non-existing-path", new(mockFile), new(mockFile), &testHandlerSettings)
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "failed to execute command:") // error is wrapped
	requireExecCode(t, err, errorutil.CommandExecution_failedUnknownError)
}

func TestExec_failure_fdClosed(t *testing.T) {
	out := new(mockFile)
	require.Nil(t, out.Close())

	_, err := Exec(testContext, "date", "/", out, out, &testHandlerSettings)
	require.NotNil(t, err)
	require.Contains(t, err.Error(), "file closed") // error is wrapped
	requireExecCode(t, err, errorutil.CommandExecution_failedUnknownError)
}

func TestExec_failure_redirectsStdStreams_closesFds(t *testing.T) {
	o, e := new(mockFile), new(mockFile)
	require.False(t, o.closed, "stdout open")
	require.False(t, e.closed, "stderr open")

	_, err := Exec(testContext, `/bin/echo 'I am stdout!'>&1; /bin/echo 'I am stderr!'>&2; exit 12`, "/", o, e, &testHandlerSettings)
	require.NotNil(t, err)
	requireExecCode(t, err, errorutil.CommandExecution_failureExitCode)
	require.Equal(t, "I am stdout!\n", string(o.b.Bytes()))
	require.Equal(t, "I am stderr!\n", string(e.b.Bytes()))
	require.True(t, o.closed, "stdout closed")
	require.True(t, e.closed, "stderr closed")
}

func TestExecCmdInDir(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	err, exitCode := ExecCmdInDir(testContext, "/bin/echo 'Hello world'", dir, &testHandlerSettings)
	require.Nil(t, err)
	require.True(t, fileExists(t, filepath.Join(dir, "stdout")), "stdout file should be created")
	require.True(t, fileExists(t, filepath.Join(dir, "stderr")), "stderr file should be created")
	require.Equal(t, constants.ExitCode_Okay, exitCode)

	b, err := ioutil.ReadFile(filepath.Join(dir, "stdout"))
	require.Nil(t, err)
	require.Equal(t, "Hello world\n", string(b))

	b, err = ioutil.ReadFile(filepath.Join(dir, "stderr"))
	require.Nil(t, err)
	require.EqualValues(t, 0, len(b), "stderr file must be empty")
}

func TestExecCmdInDir_cantOpenError(t *testing.T) {
	err, exitCode := ExecCmdInDir(testContext, "/bin/echo 'Hello world'", "/non-existing-dir", &testHandlerSettings)
	requireExecCode(t, err, errorutil.Os_FailedToOpenStdOut)
	require.Contains(t, err.Error(), "failed to open stdout file")
	require.NotEqual(t, constants.ExitCode_Okay, exitCode)
}

func TestExecCmdInDir_truncates(t *testing.T) {
	dir, err := ioutil.TempDir("", "")
	require.Nil(t, err)
	defer os.RemoveAll(dir)

	err, exitCode := ExecCmdInDir(testContext, "/bin/echo '1:out'; /bin/echo '1:err'>&2", dir, &testHandlerSettings)
	require.Nil(t, err)
	require.Equal(t, constants.ExitCode_Okay, exitCode)

	err, exitCode = ExecCmdInDir(testContext, "/bin/echo '2:out'; /bin/echo '2:err'>&2", dir, &testHandlerSettings)
	require.Nil(t, err)
	require.Equal(t, constants.ExitCode_Okay, exitCode)

	b, err := ioutil.ReadFile(filepath.Join(dir, "stdout"))
	require.Nil(t, err)
	require.Equal(t, "2:out\n", string(b), "stdout did not truncate")

	b, err = ioutil.ReadFile(filepath.Join(dir, "stderr"))
	require.Nil(t, err)
	require.Equal(t, "2:err\n", string(b), "stderr did not truncate")
}

func Test_logPaths(t *testing.T) {
	stdout, stderr := LogPaths("/tmp")
	require.Equal(t, "/tmp/stdout", stdout)
	require.Equal(t, "/tmp/stderr", stderr)
}

// Test utilities

type mockFile struct {
	b      bytes.Buffer
	closed bool
}

func (m *mockFile) Write(p []byte) (n int, err error) {
	if m.closed {
		return 0, errors.New("file closed")
	}
	return m.b.Write(p)
}

func (m *mockFile) Close() error {
	m.closed = true
	return nil
}

func fileExists(t *testing.T, path string) bool {
	// This raw os.Stat probe checks fixtures, not a production error boundary.
	_, err := os.Stat(path)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("failed to check if %s exists: %v", path, err)
	return false
}
