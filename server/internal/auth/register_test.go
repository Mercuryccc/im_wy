package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"im/server/internal/protocol"
)

func application(username string) protocol.AuthRegisterRequest {
	return protocol.AuthRegisterRequest{Name: "赵敏", DeptID: 3, Title: "工程师", Username: username, Phone: "13800001234",
		Password: "Regpass88", Note: "新入职", Platform: "web"}
}

func (e *env) register(req protocol.AuthRegisterRequest) *httptest.ResponseRecorder {
	return e.do("POST", "/api/v1/auth/register", req)
}

func (e *env) regStatus(username, password string) *httptest.ResponseRecorder {
	return e.do("POST", "/api/v1/auth/register/status", protocol.AuthRegisterStatusRequest{Username: username, Password: password})
}

// 验收：注册页部门列表里没有设了隔离的部门（由组织模块经 Departments 给出）；不在列表里的部门不能提交。
func TestRegisterDepartments(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		rec := e.do("GET", "/api/v1/auth/register/departments", nil)
		wantStatus(t, rec, http.StatusOK)
		list := decode[protocol.AuthRegisterDeptListResponse](t, rec)
		if len(list.Items) != 3 || list.Items[1].ParentID == nil || *list.Items[1].ParentID != 1 || list.Items[0].ParentID != nil {
			t.Errorf("items = %+v", list.Items)
		}
		app := application("IT0090")
		app.DeptID = 7 // 保卫处：设了隔离，不在注册页的列表里
		err := wantErr(t, e.register(app), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if f := err.Details["fields"].(map[string]any); f["dept_id"] != "not_found" {
			t.Errorf("fields = %v", f)
		}
	})
}

// 不传 Departments 时（NoDepartments）：列表为空，提交一律拒绝。
func TestRegisterNoDepartments(t *testing.T) {
	svc := New(Config{Store: newMemStore(), Hasher: &Hasher{Time: 1, Memory: 64, Threads: 1}})
	list, err := svc.RegisterDepts(t.Context())
	if err != nil || list.Items == nil || len(list.Items) != 0 {
		t.Fatalf("RegisterDepts = %+v, %v", list, err)
	}
	_, err = svc.Register(t.Context(), application("IT0090"), "10.0.0.1")
	var e *Error
	if !errors.As(err, &e) || e.Body.Code != protocol.CodeInvalidRequest {
		t.Fatalf("Register = %v", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		bad := protocol.AuthRegisterRequest{Name: strings.Repeat("名", 33), Title: strings.Repeat("职", 33), Username: strings.Repeat("x", 33),
			Phone: "1380000123", Note: strings.Repeat("说", 201), Platform: "mac"}
		err := wantErr(t, e.register(bad), http.StatusBadRequest, protocol.CodeInvalidRequest)
		want := map[string]any{"name": "too_long", "dept_id": "required", "title": "too_long", "username": "too_long",
			"phone": "invalid", "password": "required", "note": "too_long", "platform": "invalid"}
		f := err.Details["fields"].(map[string]any)
		for k, v := range want {
			if f[k] != v {
				t.Errorf("fields[%s] = %v, want %v", k, f[k], v)
			}
		}
		err = wantErr(t, e.register(protocol.AuthRegisterRequest{Name: "  "}), http.StatusBadRequest, protocol.CodeInvalidRequest)
		if f := err.Details["fields"].(map[string]any); f["name"] != "required" || f["username"] != "required" || f["phone"] != "required" {
			t.Errorf("fields = %v", f)
		}
		for _, no := range []string{"张三", "ＩＴ００１２", " IT0012", "IT 0012", "IT0012。"} {
			err = wantErr(t, e.register(application(no)), http.StatusBadRequest, protocol.CodeInvalidRequest)
			if f := err.Details["fields"].(map[string]any); f["username"] != "invalid" {
				t.Errorf("工号 %q：%v", no, f)
			}
		}

		app := application("IT0090")
		app.Password = "it0090"
		err = wantErr(t, e.register(app), http.StatusBadRequest, protocol.CodeAuthWeakPassword)
		if fr := err.Details["failed_rules"].([]any); !slices.Equal(fr, []any{"min_length", "upper_lower", "not_username"}) {
			t.Errorf("failed_rules = %v", fr)
		}
	})
}

// 提交申请后可查进度；待审核或被退回的账号不能登录并返回原因。
func TestRegisterFlow(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		rec := e.register(application("IT0090"))
		wantStatus(t, rec, http.StatusCreated)
		reg := decode[protocol.AuthRegistration](t, rec)
		if reg.Status != "pending" || reg.DeptName != "信息技术部" || !reg.SubmittedAt.Equal(e.clock.Now()) || reg.Reviewer != nil || reg.RejectReason != nil {
			t.Errorf("reg = %+v", reg)
		}
		if strings.Contains(rec.Body.String(), "Regpass88") {
			t.Error("响应里不应有密码")
		}

		// 验收：待审核的账号不能登录并返回原因。
		err := wantErr(t, e.loginRec("IT0090", "Regpass88", "web"), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
		if !strings.Contains(err.Msg, "IT0090") {
			t.Errorf("msg = %q", err.Msg)
		}
		// 密码不对时与密码错误相同，不泄露有申请。
		wantErr(t, e.loginRec("IT0090", "Wrong", "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		err = wantErr(t, e.regStatus("IT0090", "Wrong"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(3) {
			t.Errorf("查询进度与登录共用失败次数：remaining_attempts = %v", err.Details["remaining_attempts"])
		}

		rec = e.regStatus("IT0090", "Regpass88") // 密码正确，计数清零
		wantStatus(t, rec, http.StatusOK)
		if decode[protocol.AuthRegistration](t, rec).Status != "pending" {
			t.Error("进度应为 pending")
		}
		err = wantErr(t, e.loginRec("IT0090", "Wrong", "web"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		if err.Details["remaining_attempts"] != float64(4) {
			t.Errorf("密码正确后计数应清零：remaining_attempts = %v", err.Details["remaining_attempts"])
		}
		wantErr(t, e.regStatus("IT0091", "Regpass88"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		wantErr(t, e.regStatus("", ""), http.StatusBadRequest, protocol.CodeInvalidRequest)

		// 已有申请或已有账号的工号不能再提交（不区分大小写）。
		wantErr(t, e.register(application("it0090")), http.StatusConflict, protocol.CodeAuthUsernameTaken)
		e.user("IT0002", "李娜")
		wantErr(t, e.register(application("IT0002")), http.StatusConflict, protocol.CodeAuthUsernameTaken)

		// 验收：被退回的账号不能登录并返回原因。
		reviewer := e.user("IT0001", "管理员")
		e.clock.advance(time.Hour)
		e.seed.review(t, "IT0090", "rejected", "工号填错了", reviewer, "dept_admin", e.clock.Now())
		err = wantErr(t, e.loginRec("IT0090", "Regpass88", "web"), http.StatusForbidden, protocol.CodeAuthRegistrationRejected)
		if err.Details["reason"] != "工号填错了" {
			t.Errorf("details = %v", err.Details)
		}
		reg = decode[protocol.AuthRegistration](t, e.regStatus("IT0090", "Regpass88"))
		if reg.Status != "rejected" || reg.RejectReason == nil || *reg.RejectReason != "工号填错了" || reg.Reviewer == nil ||
			*reg.Reviewer != (protocol.AuthReviewer{Name: "管理员", Role: "dept_admin"}) || reg.ReviewedAt == nil {
			t.Errorf("reg = %+v", reg)
		}
	})
}

// 工号已有另外建的账号时，没有通过的申请不能用来清零那个账号的输错次数：猜错照常累计到锁定。
func TestRegisterTakenByAccount(t *testing.T) {
	for _, status := range []string{"pending", "rejected"} {
		eachStore(t, func(t *testing.T, e *env) {
			wantStatus(t, e.register(application("IT0090")), http.StatusCreated)
			if status == "rejected" {
				e.seed.review(t, "IT0090", status, "不对", e.user("IT0001", "管理员"), "sysadmin", e.clock.Now())
			}
			e.user("IT0090", "张伟")
			for i := range 4 {
				try := func() *httptest.ResponseRecorder { return e.loginRec("IT0090", "Wrong", "web") }
				if i%2 == 1 {
					try = func() *httptest.ResponseRecorder { return e.regStatus("IT0090", "Regpass88") } // 申请时设的密码
				}
				err := wantErr(t, try(), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
				if err.Details["remaining_attempts"] != float64(4-i) {
					t.Errorf("%s 第 %d 次：remaining_attempts = %v", status, i+1, err.Details["remaining_attempts"])
				}
			}
			e.regStatus("IT0090", "Regpass88")
			if code := decode[protocol.ErrorBody](t, e.loginRec("IT0090", "Wrong", "web")).Err.Code; code != protocol.CodeAuthAccountLocked {
				t.Errorf("%s：第 5 次以后 = %s", status, code)
			}
		})
	}
}

// 修改申请：待审核的提交时间不变；被退回的改后回到待审核，提交时间更新、审核记录清空；可以改工号；已通过的不能改。
func TestRegisterUpdate(t *testing.T) {
	eachStore(t, func(t *testing.T, e *env) {
		wantStatus(t, e.register(application("IT0090")), http.StatusCreated)
		submitted := e.clock.Now()
		e.clock.advance(time.Minute)

		app := application("IT0090")
		app.Password = ""
		app.Name = "赵敏敏"
		update := func(username, password string, app protocol.AuthRegisterRequest) *httptest.ResponseRecorder {
			return e.do("PUT", "/api/v1/auth/register", protocol.AuthRegisterUpdateRequest{Username: username, Password: password, Application: app})
		}
		rec := update("IT0090", "Regpass88", app)
		wantStatus(t, rec, http.StatusOK)
		reg := decode[protocol.AuthRegistration](t, rec)
		if reg.Name != "赵敏敏" || !reg.SubmittedAt.Equal(submitted) {
			t.Errorf("待审核的修改：reg = %+v", reg)
		}
		wantErr(t, update("IT0090", "Wrong", app), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)

		reviewer := e.user("IT0001", "管理员")
		e.seed.review(t, "IT0090", "rejected", "工号填错了", reviewer, "sysadmin", e.clock.Now())
		e.clock.advance(time.Minute)
		e.user("IT0002", "李娜")
		app.Username = "IT0002"
		wantErr(t, update("IT0090", "Regpass88", app), http.StatusConflict, protocol.CodeAuthUsernameTaken)

		// 改工号；沿用原密码时按新工号重新校验密码规则。
		app.Username = "Regpass88"
		err := wantErr(t, update("IT0090", "Regpass88", app), http.StatusBadRequest, protocol.CodeAuthWeakPassword)
		if fr := err.Details["failed_rules"].([]any); len(fr) != 1 || fr[0] != "not_username" {
			t.Errorf("failed_rules = %v", fr)
		}
		app.Username = "IT0095"
		app.Password = "Newreg99"
		rec = update("IT0090", "Regpass88", app)
		wantStatus(t, rec, http.StatusOK)
		reg = decode[protocol.AuthRegistration](t, rec)
		if reg.Status != "pending" || reg.Username != "IT0095" || !reg.SubmittedAt.Equal(e.clock.Now()) || reg.ReviewedAt != nil ||
			reg.Reviewer != nil || reg.RejectReason != nil {
			t.Errorf("被退回后重新提交：reg = %+v", reg)
		}
		wantErr(t, e.regStatus("IT0090", "Regpass88"), http.StatusUnauthorized, protocol.CodeAuthWrongPassword)
		wantErr(t, e.loginRec("IT0095", "Newreg99", "web"), http.StatusForbidden, protocol.CodeAuthRegistrationPending)
		wantStatus(t, e.register(application("IT0090")), http.StatusCreated) // 旧工号已释放

		// 审核通过、账号已开通：用账号的密码查进度，不能再修改。
		e.seed.review(t, "IT0095", "approved", "", reviewer, "sysadmin", e.clock.Now())
		hash, herr := e.svc.hasher.Hash("Newreg99")
		if herr != nil {
			t.Fatal(herr)
		}
		e.seed.addUser(t, "IT0095", "赵敏敏", hash, false)
		rec = e.regStatus("IT0095", "Newreg99")
		wantStatus(t, rec, http.StatusOK)
		if reg := decode[protocol.AuthRegistration](t, rec); reg.Status != "approved" || reg.Reviewer == nil {
			t.Errorf("reg = %+v", reg)
		}
		wantErr(t, update("IT0095", "Newreg99", app), http.StatusConflict, protocol.CodeAuthAlreadyApproved)
		wantStatus(t, e.loginRec("IT0095", "Newreg99", "web"), http.StatusOK)
	})
}

// 申请人修改时管理员正好通过：修改要等审核的事务结束，然后告诉他已通过，不把申请改回审核中。
func TestRegisterUpdateWhileApproving(t *testing.T) {
	e := newMySQLEnv(t)
	wantStatus(t, e.register(application("IT0090")), http.StatusCreated)
	tx, err := e.svc.store.(*MySQLStore).db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("UPDATE registrations SET status = 'approved'"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.svc.RegisterUpdate(context.Background(), protocol.AuthRegisterUpdateRequest{Username: "IT0090", Password: "Regpass88",
			Application: application("IT0090")}, "192.0.2.7")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("没有等审核结束：%v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var ae *Error
	if err := <-done; !errors.As(err, &ae) || ae.Body.Code != protocol.CodeAuthAlreadyApproved {
		t.Errorf("err = %v", err)
	}
}
