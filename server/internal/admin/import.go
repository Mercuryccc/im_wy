package admin

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"im/server/internal/xlsx"
)

// Excel 导入人员和部门（docs/api/http/admin.md「Excel 导入」）。

const (
	sheetUsers = "人员"
	sheetDepts = "部门"
	// 以它开头的行是模板里的示例，不导入。
	examplePrefix = "示例"
)

// 两个工作表的表头。
var (
	userColumns = []string{"姓名", "工号", "手机号", "部门", "职务", "邮箱", "入职日期"}
	deptColumns = []string{"部门路径", "部门编号"}
)

func (h *Handler) importTemplate(*gin.Context, *Actor) (int, any, error) {
	return http.StatusOK, &workbook{"人员导入模板.xlsx", []xlsx.Sheet{
		{Name: sheetUsers, Dates: []int{6}, Rows: [][]string{userColumns,
			{examplePrefix + "：张三", "IT0100", "13800000100", "信息技术部/运维组、综合办公室", "运维工程师", "zhangsan@example.com", "2026-12-01"}}},
		{Name: sheetDepts, Rows: [][]string{deptColumns, {examplePrefix + "：信息技术部/运维组", "D-010201"}}},
	}}, nil
}
