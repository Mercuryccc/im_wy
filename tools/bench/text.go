package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"unicode/utf8"
)

// 造句用的词。高频词单独一组，出现得最多；其余按“越靠前越常用”选。
var (
	commonWords = strings.Fields(`的 我们 今天 了 是 在 请 一下 大家 已经 可以 需要 好 我 你 这个 收到 谢谢 不 有 就 明天 还是 没有
		现在 看 发 到 和 等 麻烦 辛苦 什么 时候 先 再 都 要 把 给`)
	workWords = strings.Fields(`会议 项目 方案 材料 系统 文件 通知 工作 时间 问题 部门 领导 审核 报告 数据 合同 流程 安排 计划 测试
		服务器 网络 更新 版本 修改 确认 提交 完成 处理 联系 电话 邮件 附件 表格 模板 会议室 投影仪 打印机 办公室 签字 盖章 归档
		采购 预算 发票 报销 验收 交付 上线 部署 备份 恢复 故障 告警 日志 权限 账号 密码 登录 培训 考勤 请假 出差 加班 值班 交接
		进度 汇总 周报 月报 总结 纪要 讨论 评审 需求 设计 开发 接口 数据库 性能 优化 安全 检查 整改 隐患 巡检 维修 设备 仓库
		库存 物料 供应商 客户 投标 招标 报价 付款 财务 审计 人事 招聘 面试 入职 离职 档案 制度 规范 标准 指标 考核 评价 反馈
		意见 建议 调研 分析 统计 图表 图纸 工程 施工 现场 质量 监理 竣工 结算 质保 售后 投诉 回访 宣传 活动 展览 接待 参观
		车辆 停车场 食堂 宿舍 消防 演练 应急 预案 值守 春节 国庆 假期 天气 暴雨 停电 停水 空调 电梯 门禁 监控 摄像头 光纤
		交换机 路由器 防火墙 虚拟机 存储 磁盘 内存 补丁 漏洞 扫描 加固 证书 域名 机房 机柜 电源 温度 湿度 中华人民共和国
		信息技术部 综合管理部 质量管理体系 年度工作会议 安全生产责任制 固定资产 知识产权 软件著作权 高新技术 科研课题 实验室 样品
		检测 校准 仪器 试剂 论文 专利 期刊 答辩 开题 中期 结题 经费 专家 委员会 理事会 秘书处 党支部 工会 团委 志愿者 体检 保险
		公积金 社保 工资 奖金 津贴 职称 晋升 竞聘 轮岗 借调 挂职`)
	fileKinds = strings.Fields(`报告.pdf 方案.docx 汇总.xlsx 纪要.txt 说明.md 清单.xlsx 总结.docx 合同.pdf`)
	surnames  = []rune(`王李张刘陈杨黄赵吴周徐孙马朱胡郭何高林罗郑梁谢宋唐许韩冯邓曹彭曾肖田董袁潘于蒋蔡余杜叶程苏魏吕丁任沈`)
	givens    = []rune(`伟芳娜敏静丽强磊军洋勇艳杰娟涛明超秀霞平刚桂英华玉兰建国志文海波宇晨欣怡子涵梓萱浩然雨桐思远佳琪俊凯诗婷`)
	// 罕见词由这些字两两随机组成，让索引里的词条数接近真实语料的长尾。
	rareChars = func() []rune {
		seen := map[rune]bool{}
		var out []rune
		for _, c := range strings.Join(workWords, "") + string(surnames) + string(givens) {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
		return out
	}()
)

func pow(a, b float64) float64 { return math.Pow(a, b) }

func pick(r *rand.Rand, words []string) string { return words[r.IntN(len(words))] }

// pickCommon 选一个词，越靠前的越常见。
func pickCommon(r *rand.Rand, words []string) string {
	f := r.Float64()
	return words[int(f*f*float64(len(words)))]
}

func randomName(r *rand.Rand) string {
	name := []rune{surnames[r.IntN(len(surnames))], givens[r.IntN(len(givens))]}
	if r.IntN(100) < 70 {
		name = append(name, givens[r.IntN(len(givens))])
	}
	return string(name)
}

func randomCode(r *rand.Rand) string {
	return fmt.Sprintf("%c%c-%04d", 'A'+r.IntN(26), 'A'+r.IntN(26), r.IntN(10000))
}

func randomRare(r *rand.Rand) string {
	return string([]rune{rareChars[r.IntN(len(rareChars))], rareChars[r.IntN(len(rareChars))]})
}

// words 往 b 里写词，直到 more（已写的词数、字数）返回 false；每隔几个词加一个标点。
func (w *World) words(r *rand.Rand, b *strings.Builder, more func(words, chars int) bool) {
	untilMark := 3 + r.IntN(6)
	for n, chars := 0, 0; more(n, chars); n++ {
		var s string
		switch p := r.IntN(100); {
		case p < 38:
			s = pickCommon(r, commonWords)
		case p < 86:
			s = pickCommon(r, workWords)
		case p < 90:
			s = w.Names[1+r.IntN(numUsers)]
		case p < 91:
			s = randomCode(r)
		case p < 97:
			s = randomRare(r)
		default:
			s = fmt.Sprintf("%d月%d日", 1+r.IntN(12), 1+r.IntN(28))
		}
		if untilMark--; untilMark == 0 {
			s += string([]rune("，。，！，？")[r.IntN(6)])
			untilMark = 3 + r.IntN(6)
		}
		b.WriteString(s)
		chars += utf8.RuneCountInString(s)
	}
}
