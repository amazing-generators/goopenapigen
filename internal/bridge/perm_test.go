package bridge

import (
	"strings"
	"testing"
)

// // // // // // // // // //

const cPermOgenSource = `
package api

import "context"

type Handler interface {
	SystemGet(ctx context.Context, params SystemGetParams) (SystemGetRes, error)
	HealthGet(ctx context.Context) (*HealthObj, error)
}

type SystemGetParams struct{}
type SystemGetRes interface{ systemGetRes() }
type HealthObj struct{}
`

const cPermOgenSchemaSource = `
package api

type PermObj string

const (
	PermObjDevSystem          PermObj = "dev.system"
	PermObjDevAllSystemRead   PermObj = "dev.all_system.read"
	PermObjDevAllSystemWriteUser PermObj = "dev.all_system.write.user"
)
`

func permDocumentForTest(systemPerm any, healthPerm any) map[string]any {
	systemMap := map[string]any{"operationId": "SystemGet", "x-func": "SystemGet"}
	if systemPerm != nil {
		systemMap["x-perm"] = systemPerm
	}
	healthMap := map[string]any{"operationId": "HealthGet", "x-func": "HealthGet"}
	if healthPerm != nil {
		healthMap["x-perm"] = healthPerm
	}
	return map[string]any{
		"paths": map[string]any{
			"/systems/{id}": map[string]any{"get": systemMap},
			"/health":       map[string]any{"get": healthMap},
		},
	}
}

func generatePermForTest(t *testing.T, documentMap map[string]any, requireFlag bool) (string, error) {
	t.Helper()
	ogenDir := t.TempDir()
	writeBridgeTestFile(t, ogenDir, "oas_server_gen.go", cPermOgenSource)
	writeBridgeTestFile(t, ogenDir, "oas_schemas_gen.go", cPermOgenSchemaSource)
	dataArr, err := Generate(ConfigObj{
		OgenDir:      ogenDir,
		PackageName:  "api",
		Document:     documentMap,
		PermType:     "PermObj",
		RequireXPerm: requireFlag,
	})
	return string(dataArr), err
}

// //

func TestGeneratePermBridge(t *testing.T) {
	sourceText, err := generatePermForTest(t, permDocumentForTest([]any{"dev.all_system.read", "dev.system"}, []any{}), true)
	if err != nil {
		t.Fatalf("generate bridge: %v", err)
	}

	for _, expectedText := range []string{
		"var ErrPermDenied = errors.New(\"permission denied\")",
		"var permSystemGet = []PermObj{PermObjDevAllSystemRead, PermObjDevSystem}",
		"func grantedPerms(ctx context.Context, funcObj FuncInterface, requiredArr []PermObj) ([]PermObj, error)",
		"Perms(ctx context.Context) ([]PermObj, error)",
		"SystemGet(ctx context.Context, params SystemGetParams, permArr []PermObj) (SystemGetRes, error)",
		"permArr, err := grantedPerms(ctx, obj.FuncObj, permSystemGet)",
		"var zero0 SystemGetRes",
		"return obj.FuncObj.SystemGet(ctx, params, permArr)",
		"HealthGet(ctx context.Context) (*HealthObj, error)",
		"return obj.FuncObj.HealthGet(ctx)",
	} {
		if !strings.Contains(sourceText, expectedText) {
			t.Fatalf("generated bridge does not contain %q:\n%s", expectedText, sourceText)
		}
	}
	if strings.Contains(sourceText, "permHealthGet") {
		t.Fatalf("public operation must not get a permission check:\n%s", sourceText)
	}
}

func TestGeneratePermWithoutUsageHasNoHook(t *testing.T) {
	sourceText, err := generatePermForTest(t, permDocumentForTest([]any{}, []any{}), true)
	if err != nil {
		t.Fatalf("generate bridge: %v", err)
	}
	if strings.Contains(sourceText, "Perms(ctx") || strings.Contains(sourceText, "grantedPerms") {
		t.Fatalf("permission hook must be generated only when used:\n%s", sourceText)
	}
	if !strings.Contains(sourceText, "var ErrPermDenied") {
		t.Fatalf("ErrPermDenied must exist whenever -perm-type is set:\n%s", sourceText)
	}
}

func TestGeneratePermErrors(t *testing.T) {
	for _, caseObj := range []struct {
		name        string
		documentMap map[string]any
		require     bool
		errText     string
	}{
		{name: "unknown value", documentMap: permDocumentForTest([]any{"dev.typo"}, []any{}), errText: `unknown permission "dev.typo"`},
		{name: "missing", documentMap: permDocumentForTest([]any{"dev.system"}, nil), require: true, errText: "missing x-perm"},
		{name: "not array", documentMap: permDocumentForTest("dev.system", []any{}), errText: "must be an array"},
		{name: "duplicate", documentMap: permDocumentForTest([]any{"dev.system", "dev.system"}, []any{}), errText: "duplicated"},
	} {
		if _, err := generatePermForTest(t, caseObj.documentMap, caseObj.require); err == nil || !strings.Contains(err.Error(), caseObj.errText) {
			t.Fatalf("%s: unexpected error %v", caseObj.name, err)
		}
	}
}

func TestGeneratePermRejectsHookCollision(t *testing.T) {
	documentMap := permDocumentForTest([]any{"dev.system"}, []any{})
	documentMap["paths"].(map[string]any)["/health"].(map[string]any)["get"].(map[string]any)["x-func"] = "Perms"
	if _, err := generatePermForTest(t, documentMap, false); err == nil || !strings.Contains(err.Error(), "collides with the permission hook") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestValidatePermMappingsRequiresType(t *testing.T) {
	if _, err := ValidateMappings(ConfigObj{Document: permDocumentForTest([]any{"dev.system"}, []any{})}); err == nil {
		t.Fatal("x-perm without -perm-type must fail")
	}
	if _, err := ValidateMappings(ConfigObj{Document: permDocumentForTest([]any{}, nil), RequireXPerm: true}); err == nil {
		t.Fatal("missing x-perm with require must fail")
	}
}

func TestValidatePermMappingsWarnsWhenOperationIDAndXPermAreMissing(t *testing.T) {
	documentMap := map[string]any{
		"paths": map[string]any{
			"/health": map[string]any{"get": map[string]any{}},
		},
	}

	warningArr, err := ValidateMappings(ConfigObj{Document: documentMap, RequireXPerm: true})
	if err != nil {
		t.Fatalf("validate with -require-x-perm: %v", err)
	}
	if len(warningArr) != 1 || warningArr[0] != "GET /health: missing x-perm and operationId" {
		t.Fatalf("unexpected warnings: %v", warningArr)
	}

	warningArr, err = ValidateMappings(ConfigObj{Document: documentMap})
	if err != nil || len(warningArr) != 0 {
		t.Fatalf("validate without -require-x-perm: warnings %v, error %v", warningArr, err)
	}
}

func TestValidatePermMappingsRequiresOperationIDForPerms(t *testing.T) {
	documentMap := map[string]any{
		"paths": map[string]any{
			"/health": map[string]any{"get": map[string]any{"x-perm": []any{"dev.system"}}},
		},
	}
	if _, err := ValidateMappings(ConfigObj{Document: documentMap, PermType: "PermObj"}); err == nil || !strings.Contains(err.Error(), "GET /health requires operationId") {
		t.Fatalf("x-perm without operationId must fail, got %v", err)
	}

	documentMap["paths"].(map[string]any)["/health"].(map[string]any)["get"].(map[string]any)["x-perm"] = []any{}
	if warningArr, err := ValidateMappings(ConfigObj{Document: documentMap, RequireXPerm: true}); err != nil || len(warningArr) != 0 {
		t.Fatalf("empty x-perm without operationId: warnings %v, error %v", warningArr, err)
	}
}

func TestValidatePermMappingsWarnsWhenSecurityAllowsAnonymous(t *testing.T) {
	cWarningText := "GET /systems/{id} operationId SystemGet: x-perm is set but security allows unauthenticated requests"
	sessionArr := []any{map[string]any{"SessionAuth": []any{}}}
	for _, caseObj := range []struct {
		name           string
		globalSecurity any
		opSecurity     any
		warnFlag       bool
	}{
		{name: "no security", warnFlag: true},
		{name: "global security", globalSecurity: sessionArr},
		{name: "operation security", opSecurity: sessionArr},
		{name: "empty operation security", globalSecurity: sessionArr, opSecurity: []any{}, warnFlag: true},
		{name: "optional security", opSecurity: append([]any{map[string]any{}}, sessionArr...), warnFlag: true},
	} {
		documentMap := permDocumentForTest([]any{"dev.system"}, []any{})
		if caseObj.globalSecurity != nil {
			documentMap["security"] = caseObj.globalSecurity
		}
		if caseObj.opSecurity != nil {
			documentMap["paths"].(map[string]any)["/systems/{id}"].(map[string]any)["get"].(map[string]any)["security"] = caseObj.opSecurity
		}

		warningArr, err := ValidateMappings(ConfigObj{Document: documentMap, PermType: "PermObj"})
		if err != nil {
			t.Fatalf("%s: validate: %v", caseObj.name, err)
		}
		gotFlag := len(warningArr) == 1 && warningArr[0] == cWarningText
		if gotFlag != caseObj.warnFlag || (!caseObj.warnFlag && len(warningArr) != 0) {
			t.Fatalf("%s: unexpected warnings %v", caseObj.name, warningArr)
		}
	}
}
