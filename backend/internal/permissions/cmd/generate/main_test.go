package main

import "testing"

// TestPermissionManifestValidation 验证 IAM 清单的应用归属、稳定编码和两端常量名唯一性。
func TestPermissionManifestValidation(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
	}{
		{"其他应用", `{"application":"other","permissions":[{"code":"article.read","name":"读取"}]}`},
		{"缺名称", `{"application":"blog","permissions":[{"code":"article.read"}]}`},
		{"编码重复", `{"application":"blog","permissions":[{"code":"article.read","name":"查看"},{"code":"article.read","name":"读取"}]}`},
		{"层级缺失", `{"application":"blog","permissions":[{"code":"article..read","name":"读取"}]}`},
		{"常量名冲突", `{"application":"blog","permissions":[{"code":"content.article.read","name":"查看"},{"code":"content_article.read","name":"读取"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseManifest([]byte(tc.raw)); err == nil {
				t.Fatal("无效清单不能生成前后端权限常量")
			}
		})
	}
	codes, err := parseManifest([]byte(`{"application":"blog","permissions":[{"code":"content.article.read_all","name":"查看全部"}]}`))
	if err != nil || codes["content.article.read_all"] != "ContentArticleReadAll" {
		t.Fatalf("应支持三段编码、下划线和省略说明：%v %v", codes, err)
	}
}
