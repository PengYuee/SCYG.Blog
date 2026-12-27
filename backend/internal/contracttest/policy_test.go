package contracttest

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func Test_OpenAPI_operation_policy_matrix(t *testing.T) {
	// Given
	document := loadAuthoritativeSpec(t)
	all := operations(document)
	public := map[string]struct{}{
		"Login": {}, "AuthCallback": {}, "listArticles": {}, "getArticle": {},
		"listPublicArticleTypes": {}, "getPublicArticleType": {}, "listPublicTags": {},
		"getPublicTag": {}, "getArticleImageMedia": {}, "agentPublicSession": {},
	}

	// When / Then
	seenIDs := make(map[string]struct{}, len(all))
	for label, operation := range all {
		if operation.OperationID == "" {
			t.Fatalf("%s has no operationId", label)
		}
		if _, exists := seenIDs[operation.OperationID]; exists {
			t.Fatalf("duplicate operationId %q", operation.OperationID)
		}
		seenIDs[operation.OperationID] = struct{}{}
		assertProblemResponse(t, operation, "500")
		method, _, _ := strings.Cut(label, " ")
		isWrite := method == http.MethodPost || method == http.MethodPatch || method == http.MethodDelete
		isConditional := method == http.MethodPatch || (method == http.MethodPost && (operation.OperationID == "publishManageArticle" || operation.OperationID == "archiveManageArticle")) || (method == http.MethodDelete && operation.OperationID != "deleteArticleImage")
		if _, isPublic := public[operation.OperationID]; isPublic {
			if operation.Security == nil || len(*operation.Security) != 0 {
				t.Fatalf("%s must explicitly disable inherited security", label)
			}
		} else {
			switch operation.OperationID {
			case "agentPublicSearch":
				assertSecurityAlternatives(t, operation, []string{"PublicSearchBearerAuth"})
			case "agentGet", "agentEvents", "agentCancel":
				assertSecurityAlternatives(t, operation, []string{"PublicSearchBearerAuth", "sessionCookie"})
			default:
				if operation.Security != nil {
					t.Fatalf("%s must inherit top-level session cookie security", label)
				}
			}
			assertProblemResponse(t, operation, "401")
			// 会话内省或存储不可用时，认证中间件在内容处理器之前拒绝请求。
			if !slices.Contains(operation.Tags, "Agent") && !slices.Contains(operation.Tags, "Auth") {
				assertProblemResponse(t, operation, "503")
			}
		}
		if isConditional && slices.Contains(operation.Tags, "Articles") {
			// 版本匹配仍可能因文章当前状态拒绝，不能只声明 412。
			assertProblemResponse(t, operation, "409")
		}
		if isWrite && !slices.Contains(operation.Tags, "Agent") {
			assertProblemResponse(t, operation, "403")
		}
		assertConditionalPolicy(t, operation, isConditional)
	}
}

func Test_OpenAPI_session_cookie_and_anonymous_bearer_security_contract(t *testing.T) {
	document := loadAuthoritativeSpec(t)
	if document.Components == nil || len(document.Components.SecuritySchemes) != 2 {
		t.Fatal("components must declare Blog session and public search schemes")
	}
	cookie := document.Components.SecuritySchemes["sessionCookie"]
	if cookie == nil || cookie.Value == nil || cookie.Value.Type != "apiKey" || cookie.Value.In != "cookie" || cookie.Value.Name != "__Host-blog-session" {
		t.Fatal("Blog authentication must use the host-only session selector cookie")
	}
	public := document.Components.SecuritySchemes["PublicSearchBearerAuth"]
	if public == nil || public.Value == nil || public.Value.Type != "http" || public.Value.Scheme != "bearer" {
		t.Fatal("public search must use HTTP bearer")
	}
	if len(document.Security) != 1 || len(document.Security[0]) != 1 {
		t.Fatal("top-level security must require exactly one scheme")
	}
	if scopes, exists := document.Security[0]["sessionCookie"]; !exists || len(scopes) != 0 {
		t.Fatal("top-level security must require sessionCookie")
	}
}

// TestExpectedUserHeaderPolicy 共享任务允许匿名访问，其他正式业务路径必须声明预期用户。
func TestExpectedUserHeaderPolicy(t *testing.T) {
	document := loadAuthoritativeSpec(t)
	for name, required := range map[string]bool{"ExpectedUser": true, "RunExpectedUser": false} {
		schema := parameterSchema(t, document, name)
		param := document.Components.Parameters[name].Value
		if param.In != openapi3.ParameterInHeader || param.Name != "X-Expected-User-Id" || param.Required != required ||
			schema.Pattern != `^[0-9a-f]{32}$` || schema.VisitJSON("abcdef0123456789abcdef0123456789") != nil {
			t.Fatalf("%s must declare the local user ID header, required=%t", name, required)
		}
	}
	for path, item := range document.Paths.Map() {
		var want string
		switch {
		case strings.HasPrefix(path, "/api/v1/manage/"), strings.HasPrefix(path, "/api/v1/ai/"),
			path == "/api/v1/article-images/{imageId}", path == "/api/v1/runs/{runId}/resume":
			want = "#/components/parameters/ExpectedUser"
		case strings.HasPrefix(path, "/api/v1/runs/"):
			want = "#/components/parameters/RunExpectedUser"
		}
		assertExpectedUserHeader(t, path, item.Parameters, want)
		// 操作级参数可以覆盖路径级定义，不能用它改变同一路径的身份条件。
		for method, operation := range item.Operations() {
			assertExpectedUserHeader(t, method+" "+path, operation.Parameters, "")
		}
	}
}

func assertExpectedUserHeader(t *testing.T, label string, params openapi3.Parameters, want string) {
	t.Helper()
	found := false
	for _, ref := range params {
		if ref.Value.In != openapi3.ParameterInHeader || !strings.EqualFold(ref.Value.Name, "X-Expected-User-Id") {
			continue
		}
		if found || want == "" || ref.Ref != want {
			t.Fatalf("%s: unexpected X-Expected-User-Id parameter %q, want %q", label, ref.Ref, want)
		}
		found = true
	}
	if want != "" && !found {
		t.Fatalf("%s: missing path parameter %s", label, want)
	}
}

func assertSecurityAlternatives(t *testing.T, operation *openapi3.Operation, schemes []string) {
	t.Helper()
	if operation.Security == nil || len(*operation.Security) != len(schemes) {
		t.Fatalf("operation %s must declare security alternatives %v", operation.OperationID, schemes)
	}
	for index, name := range schemes {
		requirement := (*operation.Security)[index]
		scopes, exists := requirement[name]
		if !exists || len(requirement) != 1 || len(scopes) != 0 {
			t.Fatalf("operation %s security alternative %d must only require %s", operation.OperationID, index, name)
		}
	}
}

func assertConditionalPolicy(t *testing.T, operation *openapi3.Operation, conditional bool) {
	t.Helper()
	var ifMatch *openapi3.Parameter
	for _, ref := range operation.Parameters {
		if ref.Value != nil && ref.Value.In == openapi3.ParameterInHeader && strings.EqualFold(ref.Value.Name, "If-Match") {
			ifMatch = ref.Value
		}
	}
	if conditional {
		if ifMatch == nil || !ifMatch.Required || ifMatch.Schema == nil || ifMatch.Schema.Value == nil {
			t.Fatalf("operation %s must require If-Match", operation.OperationID)
		}
		if ifMatch.Schema.Value.Pattern != `^"[1-9][0-9]*"$` {
			t.Fatalf("operation %s has non-strong If-Match schema", operation.OperationID)
		}
		assertProblemResponse(t, operation, "412")
		assertProblemResponse(t, operation, "428")
		return
	}
	if ifMatch != nil || operation.Responses.Value("412") != nil || operation.Responses.Value("428") != nil {
		t.Fatalf("operation %s must not declare conditional-write contract", operation.OperationID)
	}
}

func assertProblemResponse(t *testing.T, operation *openapi3.Operation, status string) {
	t.Helper()
	declared := response(t, operation, status)
	media := declared.Content.Get("application/problem+json")
	if media == nil || media.Schema == nil || media.Schema.Value == nil {
		t.Fatalf("operation %s response %s is not RFC 9457", operation.OperationID, status)
	}
}
