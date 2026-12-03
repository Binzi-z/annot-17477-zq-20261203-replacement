// Command reviewer is the offline baseline-acceptance reviewer. It only reads
// synthetic device inventories, read-only control exports, declared baselines
// and change receipts, and never performs network or endpoint inspection.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"example.com/feedback/task-17477/internal/fixture"
	"example.com/feedback/task-17477/internal/ledger"
	"example.com/feedback/task-17477/internal/load"
	"example.com/feedback/task-17477/internal/model"
	"example.com/feedback/task-17477/internal/review"
)

const toolName = "baseline-reviewer"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	var code int
	switch cmd {
	case "analyze":
		code = runAnalyze(args, false)
	case "demo":
		code = runAnalyze(args, true)
	case "verify":
		code = runVerify(args)
	case "big":
		code = runBig(args)
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Println(`离线基线验收审查器 (offline baseline acceptance reviewer)

用法:
  reviewer analyze <bundle.json|目录> [--out report.json] [--json] [--strict]
      审查指定输入束（或含 bundle.json / 标准分片文件的目录）。
  reviewer demo [--out report.json] [--json]
      审查内置合成批次 testdata/batch/bundle.json（覆盖全部结论类型与撤销）。
  reviewer verify [--out report.json] [--json]
      用独立全排列 oracle 交叉核对内置小场景，并执行撤销早于补录序列。
  reviewer big [--devices N] [--out report.json] [--json]
      生成确定性大夹具，撤销一份回执并输出实际重核计数与等价校验。

输入仅为合成数据：设备清单、磁盘加密/应用控制/审计只读导出、声明基线、变更回执、
可选签出结论与撤销记录。程序不访问网络、不检查真实终端。`)
}

// commonFlags holds output flags shared by commands.
type commonFlags struct {
	out    string
	asJSON bool
	strict bool
}

func (f *commonFlags) bind(fs *flag.FlagSet) {
	fs.StringVar(&f.out, "out", "", "write the JSON report to this file")
	fs.BoolVar(&f.asJSON, "json", false, "print the JSON report to stdout")
	fs.BoolVar(&f.strict, "strict", false, "exit 3 if error-severity findings exist")
}

func emit(rep *Report, f commonFlags) int {
	if f.out != "" {
		data, err := jsonMarshalIndent(rep)
		if err != nil {
			fmt.Fprintln(os.Stderr, "marshal report:", err)
			return 1
		}
		if err := os.WriteFile(f.out, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "write report:", err)
			return 1
		}
		fmt.Printf("JSON 报告已写入 %s\n", f.out)
	}
	if f.asJSON {
		data, _ := jsonMarshalIndent(rep)
		fmt.Println(string(data))
	} else if f.out == "" {
		fmt.Print(renderText(rep))
	} else {
		fmt.Print(renderText(rep))
	}
	if f.strict && hasErrorFindings(rep) {
		fmt.Fprintln(os.Stderr, "strict: error-severity findings present")
		return 3
	}
	return 0
}

func jsonMarshalIndent(v any) ([]byte, error) {
	return json.MarshalIndent(v, "", "  ")
}

func hasErrorFindings(r *Report) bool {
	for _, f := range r.LoadFindings {
		if f.Severity == "error" {
			return true
		}
	}
	if r.Review != nil {
		for _, f := range r.Review.Findings {
			if f.Severity == "error" {
				return true
			}
		}
	}
	for _, vc := range r.VerifyChecks {
		if !vc.Matched {
			return true
		}
	}
	if r.Big != nil && !r.Big.EquivalenceOK {
		return true
	}
	return false
}

func runAnalyze(args []string, embedded bool) int {
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	var cf commonFlags
	cf.bind(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	var b *model.Bundle
	var loadFindings []model.Finding
	inputLabel := "embedded:internal/fixture/testdata/batch/bundle.json"
	if embedded {
		var err error
		b, loadFindings, err = fixture.BatchBundle()
		if err != nil {
			fmt.Fprintln(os.Stderr, "load embedded batch:", err)
			return 1
		}
	} else {
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "analyze requires a bundle file or directory path")
			usage()
			return 2
		}
		path := fs.Arg(0)
		inputLabel = path
		var err error
		b, loadFindings, err = load.LoadPath(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "load input:", err)
			return 1
		}
	}

	rep := &Report{
		Tool:         toolName,
		Command:      map[bool]string{true: "demo", false: "analyze"}[embedded],
		Input:        inputLabel,
		GeneratedAt:  time.Now().Format(time.RFC3339),
		LoadFindings: loadFindings,
		Review:       review.Analyze(b),
		SignedViews:  b.Signed,
	}

	// Replay declared revocations through the incremental ledger from a clean
	// copy so the report can show per-receipt recompute scope while the
	// directly computed Review reflects the current (post-revocation) view.
	if len(b.Revocations) > 0 {
		clean := cloneBundle(b)
		clean.Revocations = nil
		led, err := ledger.New(clean)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ledger init:", err)
			return 1
		}
		for _, rv := range b.Revocations {
			d, err := led.Revoke(rv.ReceiptID, rv.Reason)
			if err != nil {
				fmt.Fprintln(os.Stderr, "revocation replay:", err)
				return 1
			}
			rep.RevocationDeltas = append(rep.RevocationDeltas, d)
		}
		eq, mism := led.VerifyEquivalence()
		rep.IncrementalEquivalence = eq
		if !eq {
			for _, m := range mism {
				fmt.Fprintln(os.Stderr, "incremental equivalence mismatch:", m)
			}
		}
	}
	return emit(rep, cf)
}

// cloneBundle round-trips a bundle through JSON to get an independent copy.
func cloneBundle(b *model.Bundle) *model.Bundle {
	data, err := json.Marshal(b)
	if err != nil {
		panic(err)
	}
	var c model.Bundle
	if err := json.Unmarshal(data, &c); err != nil {
		panic(err)
	}
	return &c
}
