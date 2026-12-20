package bridge

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

	"github.com/amazing-generators/goopenapigen/internal/write"
)

// // // // // // // // // //

// cPermHookName — метод FuncInterface, через который мост узнаёт права текущего запроса.
const cPermHookName = "Perms"

// cPermParamName — имя параметра x-func с правами, которые есть у пользователя из x-perm.
const cPermParamName = "permArr"

// //

// collectPermMappings читает x-perm операций: ключ — нормализованный operationId,
// пустой массив — публичная операция, отсутствие ключа — x-perm не задан.
func collectPermMappings(documentMap map[string]any, requireFlag bool) (map[string][]string, []string, error) {
	resultMap := make(map[string][]string)
	missingArr := make([]string, 0)

	pathsMap, _ := documentMap["paths"].(map[string]any)
	for _, pathText := range sortedKeys(pathsMap) {
		pathItemMap, _ := pathsMap[pathText].(map[string]any)
		for _, methodText := range sortedKeys(pathItemMap) {
			if _, isMethodFlag := httpMethodMap[strings.ToLower(methodText)]; !isMethodFlag {
				continue
			}
			operationMap, _ := pathItemMap[methodText].(map[string]any)
			operationID, _ := operationMap["operationId"].(string)
			operationID = strings.TrimSpace(operationID)
			displayText := fmt.Sprintf("%s %s", strings.ToUpper(methodText), pathText)
			if operationID == "" {
				continue // отсутствие operationId уже сообщает проверка x-func
			}

			rawValue, existsFlag := operationMap["x-perm"]
			if !existsFlag {
				if requireFlag {
					missingArr = append(missingArr, fmt.Sprintf("- %s operationId %s", displayText, operationID))
				}
				continue
			}

			valueArr, err := parsePermValue(rawValue)
			if err != nil {
				return nil, nil, fmt.Errorf("x-perm of %s operationId %s: %w", displayText, operationID, err)
			}
			resultMap[normalizeName(operationID)] = valueArr
		}
	}

	return resultMap, missingArr, nil
}

// parsePermValue принимает только массив уникальных непустых строк; [] — публичная операция.
func parsePermValue(rawValue any) ([]string, error) {
	rawArr, ok := rawValue.([]any)
	if !ok {
		return nil, fmt.Errorf("must be an array of strings, [] for a public operation")
	}

	seenMap := make(map[string]struct{}, len(rawArr))
	resultArr := make([]string, 0, len(rawArr))
	for index, itemValue := range rawArr {
		itemText, ok := itemValue.(string)
		itemText = strings.TrimSpace(itemText)
		if !ok || itemText == "" {
			return nil, fmt.Errorf("item %d must be a non-empty string", index)
		}
		if _, existsFlag := seenMap[itemText]; existsFlag {
			return nil, fmt.Errorf("item %q is duplicated", itemText)
		}
		seenMap[itemText] = struct{}{}
		resultArr = append(resultArr, itemText)
	}

	return resultArr, nil
}

// ValidatePermMappings проверяет x-perm до запуска ogen; значения сверяются с enum уже после него.
func ValidatePermMappings(documentMap map[string]any, permTypeName string, requireFlag bool) error {
	permMap, missingArr, err := collectPermMappings(documentMap, requireFlag)
	if err != nil {
		return err
	}
	if len(missingArr) > 0 {
		return fmt.Errorf("missing x-perm (use [] for public operations):\n%s", strings.Join(missingArr, "\n"))
	}
	if permTypeName == "" {
		for _, valueArr := range permMap {
			if len(valueArr) > 0 {
				return fmt.Errorf("x-perm is used but -perm-type is not set")
			}
		}
	}

	return nil
}

// //

// parsePermConsts находит в выводе ogen строковый enum прав: значение → имя константы.
// Источник истины — сгенерированный тип, поэтому опечатка в x-perm ломает генерацию.
func parsePermConsts(ogenDir string, typeName string) (map[string]string, error) {
	filePathArr, err := listGoFiles(ogenDir)
	if err != nil {
		return nil, err
	}

	typeFoundFlag := false
	constMap := make(map[string]string)
	for _, filePath := range filePathArr {
		generatedFlag, err := write.HasGeneratedHeader(filePath)
		if err != nil {
			return nil, err
		}
		if generatedFlag {
			continue
		}

		parsedFile, err := parser.ParseFile(token.NewFileSet(), filePath, nil, 0)
		if err != nil {
			return nil, fmt.Errorf("parse generated Go file %s: %w", filePath, err)
		}
		for _, declObj := range parsedFile.Decls {
			genDeclObj, ok := declObj.(*ast.GenDecl)
			if !ok {
				continue
			}
			switch genDeclObj.Tok {
			case token.TYPE:
				for _, specObj := range genDeclObj.Specs {
					typeSpecObj := specObj.(*ast.TypeSpec)
					if typeSpecObj.Name.Name != typeName {
						continue
					}
					identObj, ok := typeSpecObj.Type.(*ast.Ident)
					if !ok || identObj.Name != "string" {
						return nil, fmt.Errorf("perm type %s must be a string enum", typeName)
					}
					typeFoundFlag = true
				}
			case token.CONST:
				collectPermConsts(genDeclObj, typeName, constMap)
			}
		}
	}

	if !typeFoundFlag {
		// ogen генерирует только схемы, на которые ссылаются операции
		return nil, fmt.Errorf("perm type %s not found in ogen output: check -perm-type and reference the enum schema from a request or response (ogen skips unreferenced schemas)", typeName)
	}
	if len(constMap) == 0 {
		return nil, fmt.Errorf("perm type %s has no enum values", typeName)
	}
	return constMap, nil
}

func collectPermConsts(genDeclObj *ast.GenDecl, typeName string, constMap map[string]string) {
	for _, specObj := range genDeclObj.Specs {
		valueSpecObj, ok := specObj.(*ast.ValueSpec)
		if !ok || len(valueSpecObj.Names) != 1 || len(valueSpecObj.Values) != 1 {
			continue
		}
		typeIdentObj, ok := valueSpecObj.Type.(*ast.Ident)
		if !ok || typeIdentObj.Name != typeName {
			continue
		}
		literalObj, ok := valueSpecObj.Values[0].(*ast.BasicLit)
		if !ok || literalObj.Kind != token.STRING {
			continue
		}
		valueText, err := strconv.Unquote(literalObj.Value)
		if err != nil {
			continue
		}
		constMap[valueText] = valueSpecObj.Names[0].Name
	}
}

// resolvePermConsts переводит значения x-perm в имена констант; неизвестное значение — ошибка.
func resolvePermConsts(operationName string, valueArr []string, constMap map[string]string) ([]string, error) {
	resultArr := make([]string, 0, len(valueArr))
	for _, valueText := range valueArr {
		constName, existsFlag := constMap[valueText]
		if !existsFlag {
			return nil, fmt.Errorf("x-perm of %s: unknown permission %q (not in the perm enum)", operationName, valueText)
		}
		resultArr = append(resultArr, constName)
	}

	return resultArr, nil
}

// applyPerms заполняет права методов моста; возвращает true, если хоть одна операция их требует.
func applyPerms(configObj ConfigObj, handlerMethodArr []RenderMethodObj, securityMethodArr []RenderMethodObj) (bool, error) {
	if configObj.PermType == "" && !configObj.RequireXPerm {
		return false, nil
	}
	permMap, missingArr, err := collectPermMappings(configObj.Document, configObj.RequireXPerm)
	if err != nil {
		return false, err
	}
	if len(missingArr) > 0 {
		return false, fmt.Errorf("missing x-perm (use [] for public operations):\n%s", strings.Join(missingArr, "\n"))
	}

	var constMap map[string]string
	usesPermFlag := false
	for index := range handlerMethodArr {
		renderObj := &handlerMethodArr[index]
		valueArr := permMap[normalizeName(renderObj.MethodObj.Name)]
		if len(valueArr) == 0 || !renderObj.UseCall {
			continue
		}
		if configObj.PermType == "" {
			return false, fmt.Errorf("x-perm of %s is set but -perm-type is not", renderObj.MethodObj.Name)
		}
		if constMap == nil {
			if constMap, err = parsePermConsts(configObj.OgenDir, configObj.PermType); err != nil {
				return false, err
			}
		}
		if renderObj.PermConstArr, err = resolvePermConsts(renderObj.MethodObj.Name, valueArr, constMap); err != nil {
			return false, err
		}
		if renderObj.PermBody, err = buildPermCallBody("obj", *renderObj); err != nil {
			return false, err
		}
		usesPermFlag = true
	}

	if usesPermFlag {
		for _, renderObj := range append(append([]RenderMethodObj{}, handlerMethodArr...), securityMethodArr...) {
			if renderObj.FuncName == cPermHookName {
				return false, fmt.Errorf("x-func %s of %s collides with the permission hook", cPermHookName, renderObj.MethodObj.Name)
			}
		}
	}
	return usesPermFlag, nil
}

// //

func permVarName(methodName string) string {
	return "perm" + methodName
}

// buildPermDeclText — общий код проверки. ErrPermDenied есть всегда при -perm-type, чтобы проект мог
// сопоставить её с 403 заранее; требования и пересечение — только если x-perm где-то используется.
func buildPermDeclText(permTypeName string, handlerMethodArr []RenderMethodObj, usesPermFlag bool) string {
	builderObj := strings.Builder{}
	builderObj.WriteString("// ErrPermDenied is returned when the caller has none of the operation's x-perm permissions.\n")
	builderObj.WriteString("var ErrPermDenied = errors.New(\"permission denied\")\n\n")
	if !usesPermFlag {
		return builderObj.String()
	}

	for _, renderObj := range handlerMethodArr {
		if len(renderObj.PermConstArr) == 0 {
			continue
		}
		fmt.Fprintf(&builderObj, "// %s is the x-perm of %s.\n", permVarName(renderObj.MethodObj.Name), renderObj.MethodObj.Name)
		fmt.Fprintf(&builderObj, "var %s = []%s{%s}\n\n", permVarName(renderObj.MethodObj.Name), permTypeName, strings.Join(renderObj.PermConstArr, ", "))
	}

	fmt.Fprintf(&builderObj, `// grantedPerms returns the permissions from requiredArr that the caller has,
// or ErrPermDenied when there are none.
func grantedPerms(ctx context.Context, funcObj FuncInterface, requiredArr []%[1]s) ([]%[1]s, error) {
	callerArr, err := funcObj.%[2]s(ctx)
	if err != nil {
		return nil, err
	}
	grantedArr := make([]%[1]s, 0, len(requiredArr))
	for _, requiredValue := range requiredArr {
		for _, callerValue := range callerArr {
			if callerValue == requiredValue {
				grantedArr = append(grantedArr, requiredValue)
				break
			}
		}
	}
	if len(grantedArr) == 0 {
		return nil, ErrPermDenied
	}
	return grantedArr, nil
}
`, permTypeName, cPermHookName)

	return builderObj.String()
}

func buildPermHookDeclaration(permTypeName string, commentsFlag bool) string {
	builderObj := strings.Builder{}
	if commentsFlag {
		builderObj.WriteString("// Perms returns the caller's permissions; it is called only for operations with a non-empty x-perm.\n")
	}
	fmt.Fprintf(&builderObj, "%s(ctx context.Context) ([]%s, error)", cPermHookName, permTypeName)
	return builderObj.String()
}

// buildPermCallBody — тело метода моста для операции с x-perm: проверка, затем вызов x-func с правами.
func buildPermCallBody(receiverName string, renderObj RenderMethodObj) (string, error) {
	methodObj := renderObj.MethodObj
	contextName := ""
	for _, paramObj := range methodObj.ParamArr {
		if paramObj.Type == "context.Context" {
			contextName = paramObj.Name
			break
		}
	}
	if contextName == "" {
		return "", fmt.Errorf("x-perm of %s: handler method has no context.Context parameter", methodObj.Name)
	}

	builderObj := strings.Builder{}
	fmt.Fprintf(&builderObj, "\t%s, err := grantedPerms(%s, %s.FuncObj, %s)\n", cPermParamName, contextName, receiverName, permVarName(methodObj.Name))
	builderObj.WriteString("\tif err != nil {\n")
	returnArr := make([]string, 0, len(methodObj.ResultArr))
	for index, resultObj := range methodObj.ResultArr {
		if resultObj.Type == "error" {
			returnArr = append(returnArr, "err")
			continue
		}
		zeroName := fmt.Sprintf("zero%d", index)
		fmt.Fprintf(&builderObj, "\t\tvar %s %s\n", zeroName, resultObj.Type)
		returnArr = append(returnArr, zeroName)
	}
	fmt.Fprintf(&builderObj, "\t\treturn %s\n\t}\n", strings.Join(returnArr, ", "))

	callArgsText := buildCallArgs(methodObj.ParamArr)
	if callArgsText != "" {
		callArgsText += ", "
	}
	fmt.Fprintf(&builderObj, "\treturn %s.FuncObj.%s(%s%s)\n", receiverName, renderObj.FuncName, callArgsText, cPermParamName)
	return builderObj.String(), nil
}
