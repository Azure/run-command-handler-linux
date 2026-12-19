package errorutil

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Azure/azure-extension-platform/vmextension"
	"github.com/stretchr/testify/require"
)

func TestEnsureClarification(t *testing.T) {
	cause := errors.New("cause")
	require.NoError(t, EnsureClarification(1, nil))
	for _, original := range []error{
		vmextension.NewErrorWithClarificationPtr(25, cause),
		vmextension.NewErrorWithClarification(-25, cause),
		fmt.Errorf("context: %w", error(vmextension.NewErrorWithClarificationPtr(26, cause))),
		fmt.Errorf("context: %w", vmextension.NewErrorWithClarification(-26, cause)),
	} {
		expected, _ := FindClarification(original)
		err := EnsureClarification(999, original)
		require.Equal(t, original, err)
		code, ok := FindClarification(err)
		require.True(t, ok)
		require.Equal(t, expected, code)
		require.ErrorIs(t, err, cause)
	}
	for _, code := range []int{1, -1} {
		err := EnsureClarification(code, cause)
		actual, ok := FindClarification(err)
		require.True(t, ok)
		require.Equal(t, code, actual)
		require.ErrorIs(t, err, cause)
	}
	_, ok := FindClarification(cause)
	require.False(t, ok)
	_, ok = FindClarification(nil)
	require.False(t, ok)
	joined := errors.Join(vmextension.NewErrorWithClarification(27, cause), vmextension.NewErrorWithClarificationPtr(28, cause))
	code, ok := FindClarification(joined)
	require.True(t, ok)
	require.Equal(t, 27, code, "pointer errors must not take precedence over earlier value errors")
	code, ok = FindClarification(errors.Join(cause, vmextension.NewErrorWithClarificationPtr(29, cause)))
	require.True(t, ok)
	require.Equal(t, 29, code)
	_, ok = FindClarification(errors.Join(cause, errors.New("another unclassified cause")))
	require.False(t, ok)
	var nilClarification *vmextension.ErrorWithClarification
	_, ok = FindClarification(nilClarification)
	require.False(t, ok)
}

func TestClarificationCodeOwnership(t *testing.T) {
	for name, tc := range map[string]struct {
		code ErrorClarificationCode
		want int
	}{
		"create data directory":          {Os_FailedToCreateDataDir, -5400},
		"delete data directory":          {Os_FailedToDeleteDataDir, -50},
		"open stdout":                    {Os_FailedToOpenStdOut, -51},
		"close stdout":                   {Os_FailedToCloseStdOut, -5013},
		"close stderr":                   {Os_FailedToCloseStdErr, -5014},
		"terminal state JSON":            {Os_InvalidTerminalGoalStatesJson, -5208},
		"stored sequence number":         {Os_InvalidStoredSequenceNumber, -4204},
		"process record format":          {Os_InvalidProcessRecordFormat, -3654},
		"process record ID":              {Os_InvalidProcessRecordId, -3655},
		"rehydrated sequence number":     {InvalidMrseqFileSequenceNumber, -5412},
		"handler environment JSON":       {Os_InvalidHandlerEnvironmentJson, -2403},
		"runtime settings count":         {UnexpectedRuntimeSettingsCount, -2414},
		"certificate thumbprint":         {MissingCertificateThumbprint, -2415},
		"protected settings encoding":    {InvalidProtectedSettingsBase64, -2416},
		"decrypted settings JSON":        {InvalidDecryptedSettingsJson, -2419},
		"settings envelope":              {InvalidSettingsJson, -3900},
		"public settings encoding":       {InvalidPublicSettingsJson, -3901},
		"public settings envelope":       {PublicSettingsNotObject, -3902},
		"handler invocation arguments":   {InvalidCommandLineArguments, -4700},
		"handler invocation operation":   {UnknownCommandLineOperation, -4701},
		"download destination open":      {FileDownload_failedToOpenDestination, -1007},
		"download destination write":     {FileDownload_failedToWriteDestination, -1009},
		"generated blob request":         {FileDownload_failedToCreateBlobRequest, -1011},
		"SAS download destination open":  {FileDownload_failedToOpenSasDestination, -1019},
		"SAS download destination write": {FileDownload_failedToWriteSasDestination, -1020},
		"empty identity token":           {Msi_emptyToken, -1028},
		"customer settings schema":       {InvalidHandlerSettingsJson, 2411},
		"invalid script type in policy":  {ExtensionPolicySettings_invalidScriptTypeSetInPolicy, 2508},
		"customer parameter":             {InvalidParameterEnvironmentVariable, 5010},
		"customer script exit":           {CommandExecution_failureExitCode, 2},
		"unsupported VM capability":      {Os_SystemdNotSupported, 3800},
		"customer RunAs user":            {CommandExecution_runAsUserNotFound, 5004},
	} {
		t.Run(name, func(t *testing.T) { require.Equal(t, tc.want, tc.code) })
	}
}

func TestCustomScriptClarificationCodeCompatibility(t *testing.T) {
	for name, tc := range map[string]struct {
		code ErrorClarificationCode
		want int
	}{
		"Storage_serverError":                                {Storage_serverError, -1},
		"BadConfig":                                          {BadConfig, -21},
		"Imds_msiError":                                      {Imds_msiError, -30},
		"FileDownload_badRequest":                            {FileDownload_badRequest, -41},
		"Os_FailedToDeleteDataDir":                           {Os_FailedToDeleteDataDir, -50},
		"Os_FailedToOpenStdOut":                              {Os_FailedToOpenStdOut, -51},
		"Os_FailedToOpenStdErr":                              {Os_FailedToOpenStdErr, -52},
		"CommandExecution_failedUnknownError":                {CommandExecution_failedUnknownError, 1},
		"CommandExecution_failureExitCode":                   {CommandExecution_failureExitCode, 2},
		"CommandExecution_interruptedByVmShutdown":           {CommandExecution_interruptedByVmShutdown, 3},
		"CommandToExecuteAndScriptNotSpecified":              {CommandToExecuteAndScriptNotSpecified, 23},
		"ClientIdObjectIdBothSpecified":                      {ClientIdObjectIdBothSpecified, 27},
		"FileDownload_unableToCreateDownloadDirectory":       {FileDownload_unableToCreateDownloadDirectory, 50},
		"FileDownload_accessDenied":                          {FileDownload_accessDenied, 52},
		"FileDownload_doesNotExist":                          {FileDownload_doesNotExist, 53},
		"FileDownload_networkingError":                       {FileDownload_networkingError, 54},
		"FileDownload_genericError":                          {FileDownload_genericError, 55},
		"FileDownload_exceededTimeout":                       {FileDownload_exceededTimeout, 56},
		"Msi_notFound":                                       {Msi_notFound, 70},
		"Msi_doesNotHaveRightPermissions":                    {Msi_doesNotHaveRightPermissions, 71},
		"Msi_GenericRetrievalError":                          {Msi_GenericRetrievalError, 72},
		"ExtensionPolicySettings_invalidPolicyFileFormat":    {ExtensionPolicySettings_invalidPolicyFileFormat, 80},
		"ExtensionPolicySettings_policyLoadFailed":           {ExtensionPolicySettings_policyLoadFailed, 81},
		"ExtensionPolicySettings_downloadedScriptNotAllowed": {ExtensionPolicySettings_downloadedScriptNotAllowed, 82},
		"ExtensionPolicySettings_commandToExecuteNotAllowed": {ExtensionPolicySettings_commandToExecuteNotAllowed, 83},
		"ExtensionPolicySettings_scriptNotAllowed":           {ExtensionPolicySettings_scriptNotAllowed, 84},
	} {
		t.Run(name, func(t *testing.T) { require.Equal(t, tc.want, tc.code) })
	}
}

// Each named code must identify exactly one production classification site.
func TestClarificationCodesHaveUniqueSites(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	files := token.NewFileSet()
	registry, err := parser.ParseFile(files, "errorclarificationcodes.go", nil, 0)
	require.NoError(t, err)
	codes := map[string]int{}
	values := map[int]string{}
	allocations := map[int]string{}
	for _, declaration := range registry.Decls {
		group, ok := declaration.(*ast.GenDecl)
		if !ok || group.Tok != token.CONST {
			continue
		}
		for _, spec := range group.Specs {
			value := spec.(*ast.ValueSpec)
			require.Len(t, value.Names, 1)
			require.Len(t, value.Values, 1)
			codeType, ok := value.Type.(*ast.Ident)
			require.True(t, ok)
			require.Equal(t, "ErrorClarificationCode", codeType.Name)
			expression := value.Values[0]
			sign := 1
			if unary, ok := expression.(*ast.UnaryExpr); ok && unary.Op == token.SUB {
				sign, expression = -1, unary.X
			}
			literal, ok := expression.(*ast.BasicLit)
			require.True(t, ok, "code values must be explicit integers")
			code, err := strconv.Atoi(literal.Value)
			require.NoError(t, err)
			code *= sign
			require.NotZero(t, code)
			name := value.Names[0].Name
			require.NotContains(t, strings.ToLower(name), "internal", "clarification names must not encode the error class")
			require.NotContains(t, strings.ToLower(name), "customerinput", "clarification names must not encode the error class")
			switch {
			case strings.HasPrefix(name, "HostGA_"),
				strings.HasPrefix(name, "Service_"),
				strings.HasPrefix(name, "Systemd_"),
				strings.HasPrefix(name, "Os_") && name != "Os_SystemdNotSupported":
				require.Negative(t, code, "%s is a handler/platform failure", name)
			case strings.HasPrefix(name, "ExtensionPolicySettings_"),
				name == "Os_SystemdNotSupported":
				require.Positive(t, code, "%s is a customer input, policy, or VM capability failure", name)
			}
			if previous, exists := values[code]; exists {
				t.Errorf("%s and %s both declare code %d", previous, name, code)
			}
			absoluteCode := code
			if absoluteCode < 0 {
				absoluteCode = -absoluteCode
			}
			if absoluteCode >= 1000 {
				if previous, exists := allocations[absoluteCode]; exists {
					t.Errorf("%s and %s reuse RunCommand allocation %d with different classifications", previous, name, absoluteCode)
				}
				allocations[absoluteCode] = name
			}
			codes[name], values[code] = code, name
		}
	}
	require.NotEmpty(t, codes)

	sites := map[string]string{}
	tested := map[string]bool{}
	identifierPattern := regexp.MustCompile(`[A-Za-z_][A-Za-z_0-9]*`)
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, "_test.go") {
			ast.Inspect(file, func(node ast.Node) bool {
				if identifier, ok := node.(*ast.Ident); ok {
					if _, exists := codes[identifier.Name]; exists {
						tested[identifier.Name] = true
					}
				}
				return true
			})
			for _, comment := range file.Comments {
				for _, name := range identifierPattern.FindAllString(comment.Text(), -1) {
					if _, exists := codes[name]; exists {
						tested[name] = true
					}
				}
			}
			return nil
		}
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "EnsureClarification" {
				return true
			}
			argument, ok := call.Args[0].(*ast.SelectorExpr)
			location := files.Position(call.Pos()).String()
			if !ok {
				t.Errorf("use a central ErrorClarificationCode constant at %s", location)
				return true
			}
			name := argument.Sel.Name
			if _, exists := codes[name]; !exists {
				t.Errorf("unregistered clarification constant %s at %s", name, location)
			}
			if previous, exists := sites[name]; exists {
				t.Errorf("%s reused at %s and %s", name, previous, location)
			}
			sites[name] = location
			return true
		})
		return nil
	})
	require.NoError(t, err)
	for name := range codes {
		if sites[name] == "" {
			t.Errorf("%s needs exactly one production classification site", name)
		}
		if !tested[name] {
			t.Errorf("%s needs an error-path test or a documented untestable-path reason", name)
		}
	}
	t.Logf("verified %d unique named clarification sites", len(sites))
}
