package model

import "testing"

func TestRestRequestModelEncryptsSensitiveFields(t *testing.T) {
	m := RestRequestModel{
		Name:             "login",
		Headers:          `[{"key":"Authorization","value":"Bearer secret-token"}]`,
		Params:           `[{"key":"token","value":"secret-token"}]`,
		Body:             `{"password":"secret-token"}`,
		RawBody:          "secret-token",
		FormFields:       `[{"key":"password","value":"secret-token","enabled":true}]`,
		UrlencodedFields: `[{"key":"password","value":"secret-token","enabled":true}]`,
		FormFiles:        `[{"fieldName":"file","fileName":"a.txt","filePath":"/tmp/a.txt"}]`,
	}
	plain := []string{m.Headers, m.Params, m.Body, m.RawBody, m.FormFields, m.UrlencodedFields, m.FormFiles}

	if err := m.BeforeSave(nil); err != nil {
		t.Fatalf("BeforeSave: %v", err)
	}
	for i, f := range []string{m.Headers, m.Params, m.Body, m.RawBody, m.FormFields, m.UrlencodedFields, m.FormFiles} {
		if f == plain[i] {
			t.Errorf("field %d was not encrypted", i)
		}
		if i == 0 && (len(f) < 4 || f[:4] != "enc:") {
			t.Errorf("field %d missing enc prefix: %q", i, f)
		}
	}
	// AfterSave 恢复内存明文，供调用方继续使用
	if err := m.AfterSave(nil); err != nil {
		t.Fatalf("AfterSave: %v", err)
	}
	for i, f := range []string{m.Headers, m.Params, m.Body, m.RawBody, m.FormFields, m.UrlencodedFields, m.FormFiles} {
		if f != plain[i] {
			t.Errorf("AfterSave field %d = %q, want %q", i, f, plain[i])
		}
	}
	// AfterFind 解密落库值
	if err := m.BeforeSave(nil); err != nil {
		t.Fatalf("BeforeSave 2: %v", err)
	}
	if err := m.AfterFind(nil); err != nil {
		t.Fatalf("AfterFind: %v", err)
	}
	for i, f := range []string{m.Headers, m.Params, m.Body, m.RawBody, m.FormFields, m.UrlencodedFields, m.FormFiles} {
		if f != plain[i] {
			t.Errorf("AfterFind field %d = %q, want %q", i, f, plain[i])
		}
	}
	// 空值保持为空（不会产生无意义密文）
	empty := RestRequestModel{}
	if err := empty.BeforeSave(nil); err != nil {
		t.Fatalf("BeforeSave empty: %v", err)
	}
	if empty.Headers != "" || empty.Body != "" {
		t.Errorf("empty fields should stay empty: %+v", empty)
	}
}

func TestRestFolderEncryptsCommonHeaders(t *testing.T) {
	f := RestFolder{Name: "api", CommonHeaders: `[{"key":"X-Api-Key","value":"secret"}]`}
	orig := f.CommonHeaders
	if err := f.BeforeSave(nil); err != nil {
		t.Fatalf("BeforeSave: %v", err)
	}
	if f.CommonHeaders == orig || f.CommonHeaders[:4] != "enc:" {
		t.Fatalf("CommonHeaders not encrypted: %q", f.CommonHeaders)
	}
	// 旧明文数据（无 enc: 前缀）AfterFind 原样保留
	legacy := RestFolder{CommonHeaders: `[{"key":"A","value":"B"}]`}
	if err := legacy.AfterFind(nil); err != nil {
		t.Fatalf("AfterFind: %v", err)
	}
	if legacy.CommonHeaders != `[{"key":"A","value":"B"}]` {
		t.Fatalf("legacy plaintext altered: %q", legacy.CommonHeaders)
	}
	if err := f.AfterSave(nil); err != nil {
		t.Fatalf("AfterSave: %v", err)
	}
	if f.CommonHeaders != orig {
		t.Fatalf("AfterSave = %q, want %q", f.CommonHeaders, orig)
	}
}
