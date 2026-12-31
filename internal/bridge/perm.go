package bridge

import (
	"fmt"
	"go/ast"
	"go/token"
	"strconv"
	"strings"
)

// // // // // // // // // //

// cPermHookName — метод FuncInterface, через который мост узнаёт права текущего запроса.
const cPermHookName = "Perms"

// cPermParamName — имя параметра x-func с правами, которые есть у пользователя из x-perm.
const cPermParamName = "permArr"

type permMappingsObj struct {
	ValueMap   map[string][]string
	WarningArr []string
}

type permEnumObj struct {
	TypeFound   bool
	InvalidType bool
	ConstMap    map[string]string
}

// //

// allowsAnonymous сообщает, пропускает ли security запрос без аутентификации:
// security не задан, пуст или содержит пустое требование {}.
func allowsAnonymous(securityValue any) bool {
	securityArr, ok := securityValue.([]any)
	if !ok || len(securityArr) == 0 {
		return true
	}
	for _, requirementValue := range securityArr {
		if requirementMap, ok := requirementValue.(map[string]any); ok && len(requirementMap) == 0 {
			return true
		}
	}
	return false
}

// parsePermValue принимает только массив уникальных непустых строк; [] отключает проверку прав.
func parsePermValue(rawValue any) ([]string, error) {
	rawArr, ok := rawValue.([]any)
	if !ok {
		return nil, fmt.Errorf("must be an array of strings, [] to skip the permission check")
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

// collectPermMappings читает x-perm операций: ключ — нормализованный operationId,
// пустой массив — проверки прав нет, отсутствие ключа — x-perm не задан.
// Мост связывает права с методом по operationId, поэтому без него непустой x-perm
// молча не проверялся бы — это ошибка.
func collectPermMappings(operationArr []operationObj, requireFlag bool) (permMappingsObj, error) {
	resultObj := permMappingsObj{ValueMap: make(map[string][]string)}
	var missingArr []string

	for _, operation := range operationArr {
		displayText := operation.Method + " " + operation.Path
		rawValue, existsFlag := operation.Document["x-perm"]
		if !existsFlag {
			if operation.ID == "" {
				if requireFlag {
					resultObj.WarningArr = append(resultObj.WarningArr, fmt.Sprintf("%s: missing x-perm and operationId", displayText))
				}
			} else if requireFlag {
				missingArr = append(missingArr, fmt.Sprintf("- %s operationId %s", displayText, operation.ID))
			}
			continue
		}

		valueArr, err := parsePermValue(rawValue)
		if err != nil {
			if operation.ID == "" {
				return permMappingsObj{}, fmt.Errorf("x-perm of %s: %w", displayText, err)
			}
			return permMappingsObj{}, fmt.Errorf("x-perm of %s operationId %s: %w", displayText, operation.ID, err)
		}
		if operation.ID == "" {
			if len(valueArr) > 0 {
				return permMappingsObj{}, fmt.Errorf("x-perm of %s requires operationId: without it the permission check cannot be generated", displayText)
			}
			continue
		}
		if len(valueArr) > 0 && allowsAnonymous(operation.Security) {
			resultObj.WarningArr = append(resultObj.WarningArr, fmt.Sprintf("%s operationId %s: x-perm is set but security allows unauthenticated requests", displayText, operation.ID))
		}
		resultObj.ValueMap[normalizeName(operation.ID)] = valueArr
	}

	if len(missingArr) > 0 {
		return permMappingsObj{}, fmt.Errorf("missing x-perm (use [] to skip the permission check):\n%s", strings.Join(missingArr, "\n"))
	}
	return resultObj, nil
}

// validatePermMappings checks x-perm before its values can be checked against the ogen enum.
func validatePermMappings(operationArr []operationObj, permTypeName string, requireFlag bool) ([]string, error) {
	mappingObj, err := collectPermMappings(operationArr, requireFlag)
	if err != nil {
		return nil, err
	}
	if permTypeName == "" {
		for _, valueArr := range mappingObj.ValueMap {
			if len(valueArr) > 0 {
				return nil, fmt.Errorf("x-perm is used but -perm-type is not set")
			}
		}
	}

	return mappingObj.WarningArr, nil
}

// //

// collect reads the permission enum and its constants from the same AST as the ogen interfaces.
func (obj *permEnumObj) collect(parsedFile *ast.File, typeName string) {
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
				obj.TypeFound = true
				identObj, ok := typeSpecObj.Type.(*ast.Ident)
				if !ok || identObj.Name != "string" {
					obj.InvalidType = true
				}
			}
		case token.CONST:
			collectPermConsts(genDeclObj, typeName, obj.ConstMap)
		}
	}
}

// validate is called only if a mapped operation uses permissions.
func (obj permEnumObj) validate(typeName string) error {
	if obj.InvalidType {
		return fmt.Errorf("perm type %s must be a string enum", typeName)
	}
	if !obj.TypeFound {
		// ogen генерирует только схемы, на которые ссылаются операции
		return fmt.Errorf("perm type %s not found in ogen output: check -perm-type and reference the enum schema from a request or response (ogen skips unreferenced schemas)", typeName)
	}
	if len(obj.ConstMap) == 0 {
		return fmt.Errorf("perm type %s has no enum values", typeName)
	}
	return nil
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
func applyPerms(configObj ConfigObj, operationArr []operationObj, enumObj permEnumObj, handlerMethodArr []RenderMethodObj, securityMethodArr []RenderMethodObj) (bool, error) {
	if configObj.PermType == "" && !configObj.RequireXPerm {
		return false, nil
	}
	mappingObj, err := collectPermMappings(operationArr, configObj.RequireXPerm)
	if err != nil {
		return false, err
	}

	usesPermFlag := false
	for index := range handlerMethodArr {
		renderObj := &handlerMethodArr[index]
		valueArr := mappingObj.ValueMap[normalizeName(renderObj.MethodObj.Name)]
		if len(valueArr) == 0 || !renderObj.UseCall {
			continue
		}
		if configObj.PermType == "" {
			return false, fmt.Errorf("x-perm of %s is set but -perm-type is not", renderObj.MethodObj.Name)
		}
		if !usesPermFlag {
			if err := enumObj.validate(configObj.PermType); err != nil {
				return false, err
			}
		}
		if renderObj.PermConstArr, err = resolvePermConsts(renderObj.MethodObj.Name, valueArr, enumObj.ConstMap); err != nil {
			return false, err
		}
		for _, paramObj := range renderObj.MethodObj.ParamArr {
			if paramObj.Type == "context.Context" {
				renderObj.PermContextName = paramObj.Name
				break
			}
		}
		if renderObj.PermContextName == "" {
			return false, fmt.Errorf("x-perm of %s: handler method has no context.Context parameter", renderObj.MethodObj.Name)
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

func writePermCheck(builderObj *strings.Builder, receiverName string, renderObj RenderMethodObj) {
	methodObj := renderObj.MethodObj
	fmt.Fprintf(builderObj, "\t%s, err := grantedPerms(%s, %s.FuncObj, %s)\n", cPermParamName, renderObj.PermContextName, receiverName, permVarName(methodObj.Name))
	builderObj.WriteString("\tif err != nil {\n")
	returnArr := make([]string, 0, len(methodObj.ResultArr))
	for index, resultObj := range methodObj.ResultArr {
		if resultObj.Type == "error" {
			returnArr = append(returnArr, "err")
			continue
		}
		zeroName := fmt.Sprintf("zero%d", index)
		fmt.Fprintf(builderObj, "\t\tvar %s %s\n", zeroName, resultObj.Type)
		returnArr = append(returnArr, zeroName)
	}
	fmt.Fprintf(builderObj, "\t\treturn %s\n\t}\n", strings.Join(returnArr, ", "))
}
