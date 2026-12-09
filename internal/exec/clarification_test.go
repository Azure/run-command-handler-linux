package exec

import (
	"bytes"
	"errors"
	"io"
	"os"
	osexec "os/exec"
	"os/user"
	"strconv"
	"testing"

	"github.com/Azure/run-command-handler-linux/internal/constants"
	"github.com/Azure/run-command-handler-linux/internal/handlersettings"
	"github.com/Azure/run-command-handler-linux/pkg/errorutil"
	"github.com/go-kit/kit/log"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func fmtCode(code int) string { return strconv.Itoa(code) }

type clarificationFile struct {
	readErr, writeErr, chownErr, chmodErr, closeErr error
	closed                                          bool
}

func (f *clarificationFile) Read([]byte) (int, error)    { return 0, f.readErr }
func (f *clarificationFile) Write(p []byte) (int, error) { return len(p), f.writeErr }
func (f *clarificationFile) Close() error                { f.closed = true; return f.closeErr }
func (f *clarificationFile) Chown(int, int) error        { return f.chownErr }
func (f *clarificationFile) Chmod(os.FileMode) error     { return f.chmodErr }

func mockExecution(t *testing.T) {
	t.Helper()
	open, mkdir, remove, lookup := openScriptFile, makeScriptDirectory, removeScriptFile, lookupRunAsUser
	setenv, run, copy, status := setEnvironment, runCommand, copyScript, commandExitStatus
	t.Cleanup(func() {
		openScriptFile, makeScriptDirectory, removeScriptFile, lookupRunAsUser = open, mkdir, remove, lookup
		setEnvironment, runCommand, copyScript, commandExitStatus = setenv, run, copy, status
	})
	openScriptFile = func(string, int, os.FileMode, int) (scriptFile, error) { return &clarificationFile{}, nil }
	makeScriptDirectory = func(string, os.FileMode) error { return nil }
	removeScriptFile = func(string) error { return nil }
	lookupRunAsUser = func(string) (*user.User, error) { return &user.User{Uid: "1000"}, nil }
	setEnvironment = func(string, string) error { return nil }
	runCommand = func(*osexec.Cmd) error { return nil }
	copyScript = func(io.Writer, io.Reader) (int64, error) { return 0, nil }
	commandExitStatus = func(error) (int, bool, bool) { return 0, false, false }
}

func TestRunAsDirectoryClarificationErrors(t *testing.T) {
	failure := errors.New("injected directory failure")
	closeFailure := errors.New("injected close failure")
	for _, test := range []struct {
		name       string
		code       int
		closeFails bool
	}{
		{"open root", errorutil.Os_FailedToOpenRunAsRootDirectory, false},
		{"create component", errorutil.Os_FailedToCreateRunAsDirectoryComponent, false},
		{"open component", errorutil.Os_FailedToOpenRunAsDirectoryComponent, false},
		{"close parent", errorutil.Os_FailedToCloseRunAsParentDirectory, false},
		{"close directory", errorutil.Os_FailedToCloseRunAsDirectory, false},
		{"open and close", errorutil.Os_FailedToOpenRunAsDirectoryComponent, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			open, openAt := openRunAsDirectory, openRunAsDirectoryAt
			mkdir, close := mkdirRunAsDirectoryAt, closeRunAsDirectory
			t.Cleanup(func() {
				openRunAsDirectory, openRunAsDirectoryAt = open, openAt
				mkdirRunAsDirectoryAt, closeRunAsDirectory = mkdir, close
			})
			openRunAsDirectory = func(string, int, uint32) (int, error) {
				if test.code == errorutil.Os_FailedToOpenRunAsRootDirectory {
					return -1, failure
				}
				return 10, nil
			}
			openRunAsDirectoryAt = func(int, string, *unix.OpenHow) (int, error) {
				switch test.code {
				case errorutil.Os_FailedToCreateRunAsDirectoryComponent:
					return -1, unix.ENOENT
				case errorutil.Os_FailedToOpenRunAsDirectoryComponent:
					return -1, failure
				default:
					return 11, nil
				}
			}
			mkdirRunAsDirectoryAt = func(int, string, uint32) error {
				return failure
			}
			closeRunAsDirectory = func(fd int) error {
				if test.closeFails {
					return closeFailure
				}
				if test.code == errorutil.Os_FailedToCloseRunAsParentDirectory && fd == 10 ||
					test.code == errorutil.Os_FailedToCloseRunAsDirectory && fd == 11 {
					return failure
				}
				return nil
			}

			err := mkdirAllNoSymlinks("/component", 0755)
			requireExecCode(t, err, test.code)
			require.ErrorIs(t, err, failure)
			if test.closeFails {
				require.ErrorIs(t, err, closeFailure)
			}
		})
	}
}

func TestRunAsDirectoryClarificationPreservedByExec(t *testing.T) {
	mockExecution(t)
	makeScriptDirectory = mkdirAllNoSymlinks
	cfg := handlersettings.HandlerSettings{}
	cfg.PublicSettings.RunAsUser = "user"
	oldRunAsDir := openRunAsDirectory
	t.Cleanup(func() { openRunAsDirectory = oldRunAsDir })
	failure := errors.New("injected root directory failure")
	openRunAsDirectory = func(string, int, uint32) (int, error) { return -1, failure }

	exitCode, err := Exec(testContext, constants.DataDir+"/download/script.sh", "/mock",
		&clarificationFile{}, &clarificationFile{}, &cfg)
	require.Equal(t, constants.ExitCode_RunAsCreateRunAsScriptFileFailed, exitCode)
	requireExecCode(t, err, errorutil.Os_FailedToOpenRunAsRootDirectory)
	require.ErrorIs(t, err, failure)
}

func TestExecutionClarificationErrors(t *testing.T) {
	failure := errors.New("injected machine failure")
	tests := []struct {
		code  int
		setup func(*handlersettings.HandlerSettings, *clarificationFile, *clarificationFile)
	}{
		{errorutil.IncorrectRunAsScriptPath, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
		}},
		{errorutil.Os_FailedToCreateRunAsDirectory, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			makeScriptDirectory = func(string, os.FileMode) error { return failure }
		}},
		{errorutil.Os_FailedToOpenRunAsSourceScript, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			openScriptFile = func(string, int, os.FileMode, int) (scriptFile, error) { return nil, failure }
		}},
		{errorutil.Os_FailedToCopyRunAsScript, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			copyScript = func(io.Writer, io.Reader) (int64, error) { return 0, failure }
		}},
		{errorutil.CommandExecution_runAsUserNotFound, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			lookupRunAsUser = func(string) (*user.User, error) { return nil, failure }
		}},
		{errorutil.Os_InvalidRunAsUserId, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			lookupRunAsUser = func(string) (*user.User, error) { return &user.User{Uid: "invalid"}, nil }
		}},
		{errorutil.Os_FailedToChangeRunAsScriptOwner, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			openScriptFile = func(string, int, os.FileMode, int) (scriptFile, error) {
				return &clarificationFile{chownErr: failure}, nil
			}
		}},
		{errorutil.Os_FailedToChangeRunAsScriptPermissions, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			openScriptFile = func(string, int, os.FileMode, int) (scriptFile, error) {
				return &clarificationFile{chmodErr: failure}, nil
			}
		}},
		{errorutil.Os_FailedToRemoveRunAsScript, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			removeScriptFile = func(string) error { return failure }
		}},
		{errorutil.Os_FailedToCreateRunAsScript, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			openScriptFile = func(_ string, flag int, _ os.FileMode, _ int) (scriptFile, error) {
				if flag&os.O_CREATE != 0 {
					return nil, failure
				}
				return &clarificationFile{}, nil
			}
		}},
		{errorutil.CommandExecution_failedUnknownError, func(_ *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			runCommand = func(*osexec.Cmd) error { return failure }
		}},
		{errorutil.CommandExecution_failureExitCode, func(_ *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			runCommand = func(*osexec.Cmd) error { return failure }
			commandExitStatus = func(error) (int, bool, bool) { return 12, false, true }
		}},
		{errorutil.CommandExecution_interruptedByVmShutdown, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.TimeoutInSeconds = 10
			runCommand = func(*osexec.Cmd) error { return failure }
			commandExitStatus = func(error) (int, bool, bool) { return -1, true, true }
		}},
		{errorutil.Os_FailedToCloseStdOut, func(_ *handlersettings.HandlerSettings, out, _ *clarificationFile) { out.closeErr = failure }},
		{errorutil.Os_FailedToCloseStdErr, func(_ *handlersettings.HandlerSettings, _, stderr *clarificationFile) { stderr.closeErr = failure }},
		{errorutil.Os_FailedToCloseRunAsSourceScript, func(cfg *handlersettings.HandlerSettings, _, _ *clarificationFile) {
			cfg.PublicSettings.RunAsUser = "user"
			openScriptFile = func(_ string, flag int, _ os.FileMode, _ int) (scriptFile, error) {
				file := &clarificationFile{}
				if flag&os.O_CREATE == 0 {
					file.closeErr = failure
				}
				return file, nil
			}
		}},
	}
	for _, test := range tests {
		t.Run(fmtCode(test.code), func(t *testing.T) {
			mockExecution(t)
			cfg := handlersettings.HandlerSettings{}
			out, stderr := &clarificationFile{}, &clarificationFile{}
			test.setup(&cfg, out, stderr)
			path := constants.DataDir + "/download/script.sh"
			if test.code == errorutil.IncorrectRunAsScriptPath {
				path = "/unexpected/script.sh"
			}
			_, err := Exec(testContext, path, "/mock/workdir", out, stderr, &cfg)
			code, ok := errorutil.FindClarification(err)
			require.True(t, ok, "error was not classified: %v", err)
			require.Equal(t, test.code, code)
			require.True(t, out.closed)
			require.True(t, stderr.closed)
		})
	}
}

func TestOutputFileClarificationErrors(t *testing.T) {
	for _, code := range []int{errorutil.Os_FailedToOpenStdOut, errorutil.Os_FailedToOpenStdErr} {
		t.Run(fmtCode(code), func(t *testing.T) {
			mockExecution(t)
			out := &clarificationFile{}
			calls := 0
			openScriptFile = func(string, int, os.FileMode, int) (scriptFile, error) {
				calls++
				if code == errorutil.Os_FailedToOpenStdOut || calls == 2 {
					return nil, errors.New("open failed")
				}
				return out, nil
			}
			err, _ := ExecCmdInDir(testContext, "unused", "/mock", &handlersettings.HandlerSettings{})
			actual, ok := errorutil.FindClarification(err)
			require.True(t, ok)
			require.Equal(t, code, actual)
			if code == errorutil.Os_FailedToOpenStdErr {
				require.True(t, out.closed)
			}
		})
	}
}

func TestExecutionPreservesLowerClarification(t *testing.T) {
	mockExecution(t)
	cause := errorutil.EnsureClarification(errorutil.InvalidSettingsJson, errors.New("lower failure"))
	runCommand = func(*osexec.Cmd) error { return cause }
	_, err := Exec(testContext, "unused", "/mock", &clarificationFile{}, &clarificationFile{}, &handlersettings.HandlerSettings{})
	code, ok := errorutil.FindClarification(err)
	require.True(t, ok)
	require.Equal(t, errorutil.InvalidSettingsJson, code)
	require.ErrorIs(t, err, cause)
}

func TestExecutionInjectedSuccess(t *testing.T) {
	for _, runAs := range []string{"", "customer"} {
		t.Run(runAs, func(t *testing.T) {
			mockExecution(t)
			cfg := handlersettings.HandlerSettings{}
			cfg.PublicSettings.RunAsUser = runAs
			cfg.PublicSettings.TimeoutInSeconds = 30
			cfg.PublicSettings.Parameters = []handlersettings.ParameterDefinition{{Name: "name", Value: "value"}, {Value: "argument"}}
			var environment map[string]string = make(map[string]string)
			setEnvironment = func(name, value string) error { environment[name] = value; return nil }
			runCommand = func(command *osexec.Cmd) error {
				require.Equal(t, "/mock/workdir", command.Dir)
				require.Contains(t, command.Args[2], " argument")
				if runAs != "" {
					require.Contains(t, command.Args[2], "sudo -n -u customer")
				}
				return nil
			}
			out, stderr := &clarificationFile{}, &clarificationFile{}
			code, err := Exec(testContext, constants.DataDir+"/download/script.sh", "/mock/workdir", out, stderr, &cfg)
			require.NoError(t, err)
			require.Zero(t, code)
			require.Equal(t, map[string]string{"name": "value"}, environment)
			require.True(t, out.closed)
			require.True(t, stderr.closed)
		})
	}
}

func TestRunAsScriptCloseFailureIsBestEffort(t *testing.T) {
	for _, scriptFails := range []bool{false, true} {
		t.Run(strconv.FormatBool(scriptFails), func(t *testing.T) {
			mockExecution(t)
			dest := &clarificationFile{closeErr: errors.New("close failed")}
			openScriptFile = func(_ string, flag int, _ os.FileMode, _ int) (scriptFile, error) {
				if flag&os.O_CREATE != 0 {
					return dest, nil
				}
				return &clarificationFile{}, nil
			}
			executed := false
			runCommand = func(command *osexec.Cmd) error {
				executed = true
				require.Contains(t, command.Args[2], "sudo -n -u user")
				if scriptFails {
					return errors.New("script failed")
				}
				return nil
			}
			commandExitStatus = func(error) (int, bool, bool) { return 12, false, true }
			cfg := handlersettings.HandlerSettings{}
			cfg.PublicSettings.RunAsUser = "user"
			var output bytes.Buffer
			ctx := log.NewContext(log.NewLogfmtLogger(&output))
			exitCode, err := Exec(ctx, constants.DataDir+"/download/script.sh", "/mock", &clarificationFile{}, &clarificationFile{}, &cfg)
			require.True(t, executed)
			require.True(t, dest.closed)
			require.Contains(t, output.String(), "clarificationCode="+strconv.Itoa(errorutil.Os_FailedToCloseRunAsScript))
			if scriptFails {
				require.Equal(t, 12, exitCode)
				code, ok := errorutil.FindClarification(err)
				require.True(t, ok)
				require.Equal(t, errorutil.CommandExecution_failureExitCode, code)
			} else {
				require.NoError(t, err)
				require.Equal(t, constants.ExitCode_Okay, exitCode)
			}
		})
	}
}

func TestEnvironmentSetupBestEffort(t *testing.T) {
	for _, lastEnvironmentFails := range []bool{false, true} {
		for _, scriptFails := range []bool{false, true} {
			t.Run(strconv.FormatBool(lastEnvironmentFails)+"/"+strconv.FormatBool(scriptFails), func(t *testing.T) {
				mockExecution(t)
				failure := errors.New("setenv failed")
				var names []string
				setEnvironment = func(name, value string) error {
					names = append(names, name)
					if name == "first" || lastEnvironmentFails {
						return failure
					}
					return nil
				}
				cfg := handlersettings.HandlerSettings{}
				cfg.PublicSettings.Parameters = []handlersettings.ParameterDefinition{
					{Name: "first", Value: "one"}, {Value: "argument"},
				}
				cfg.ProtectedSettings.ProtectedParameters = []handlersettings.ParameterDefinition{
					{Name: "last", Value: "two"}, {Value: "protectedargument"},
				}
				var output bytes.Buffer
				ctx := log.NewContext(log.NewLogfmtLogger(&output))
				args, err := setEnvironmentVariables(ctx, &cfg)
				require.Equal(t, " argument protectedargument", args)
				require.Equal(t, []string{"first", "last"}, names)
				if lastEnvironmentFails {
					require.ErrorIs(t, err, failure)
				} else {
					require.NoError(t, err, "the helper must preserve its original last-error contract")
				}
				names = nil
				output.Reset()
				executed := false
				runCommand = func(command *osexec.Cmd) error {
					executed = true
					require.Equal(t, "script.sh argument protectedargument", command.Args[2])
					if scriptFails {
						return errors.New("script failed")
					}
					return nil
				}
				commandExitStatus = func(error) (int, bool, bool) { return 12, false, true }
				exitCode, err := Exec(ctx, "script.sh", "/mock", &clarificationFile{}, &clarificationFile{}, &cfg)
				require.True(t, executed)
				require.Equal(t, []string{"first", "last"}, names)
				require.Contains(t, output.String(), "clarificationCode="+strconv.Itoa(errorutil.InvalidParameterEnvironmentVariable))
				expectedLogs := 1
				if lastEnvironmentFails {
					expectedLogs++
				}
				require.Equal(t, expectedLogs, bytes.Count(output.Bytes(), []byte("clarificationCode=")))
				if scriptFails {
					require.Equal(t, 12, exitCode)
					code, ok := errorutil.FindClarification(err)
					require.True(t, ok)
					require.Equal(t, errorutil.CommandExecution_failureExitCode, code)
				} else {
					require.NoError(t, err)
					require.Equal(t, constants.ExitCode_Okay, exitCode)
				}
			})
		}
	}
}
