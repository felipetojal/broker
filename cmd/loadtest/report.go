package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const reportName = "relatorio-testes-carga.md"

// Report é o conjunto de resultados de uma execução.
type Report struct {
	Started     time.Time `json:"started"`
	Server      string    `json:"server"`
	Ticker      string    `json:"ticker"`
	Duration    string    `json:"duration"`
	Environment string    `json:"environment"`
	Results     []Result  `json:"results"`
}

// environment descreve a máquina que gera a carga.
func environment() string {
	description := fmt.Sprintf("%s/%s, %d CPUs lógicas", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())
	if info, err := os.ReadFile("/proc/meminfo"); err == nil {
		var kib int64
		if _, err := fmt.Sscanf(string(info), "MemTotal: %d kB", &kib); err == nil {
			description += fmt.Sprintf(", %.1f GiB de memória", float64(kib)/(1<<20))
		}
	}
	if info, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(info), "\n") {
			if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "model name" {
				description += ", " + strings.TrimSpace(value)
				break
			}
		}
	}
	return description
}

// observations descreve somente o que os números mostram.
func observations(results []Result) []string {
	var lines []string
	var best Result
	for _, r := range results {
		if r.AcceptedPerSecond > best.AcceptedPerSecond {
			best = r
		}
	}
	if best.Users > 0 {
		lines = append(lines, fmt.Sprintf("A maior vazão foi de **%.1f ordens aceitas por segundo**, com %d usuários a %g ordens/s cada.",
			best.AcceptedPerSecond, best.Users, best.Rate))
	}
	for i, r := range results {
		offered := float64(r.Users) * r.Rate
		line := fmt.Sprintf("Cenário %d: carga pretendida de %.0f ordens/s, %.1f enviadas e %.1f aceitas por segundo; p95 de resposta de %.0f ms.",
			i+1, offered, r.SentPerSecond, r.AcceptedPerSecond, r.Response.P95)
		if r.AcceptedPerSecond < 0.9*offered {
			line += " **Sobrecarga:** o sistema processou menos de 90% da carga pretendida."
		}
		if r.Unanswered > 0 || r.Disconnects > 0 || r.Rejected > 0 || r.SendErrors > 0 {
			line += fmt.Sprintf(" Houve %d ordens recusadas, %d sem resposta, %d falhas de envio e %d conexões encerradas.",
				r.Rejected, r.Unanswered, r.SendErrors, r.Disconnects)
		}
		lines = append(lines, line)
	}
	for _, r := range results {
		if r.Disconnects > 0 && r.Unanswered > 0 {
			lines = append(lines, "Conexões foram encerradas com ordens ainda na fila. Causa provável: o motor só renova o prazo de leitura de 60 s ao ler um *pong* (`internal/ws/client.go`), que fica atrás das ordens enfileiradas.")
			break
		}
	}
	return lines
}

func markdown(r Report) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# Relatório de testes de carga (R12)\n")
	p("* **Data:** %s", r.Started.Format("02/01/2006 15:04 MST"))
	p("* **Máquina geradora de carga:** %s", r.Environment)
	p("* **Alvo:** `%s`, ativo %s", r.Server, r.Ticker)
	p("* **Tempo de envio por cenário:** %s\n", r.Duration)
	p("## Método\n")
	p("Cada usuário virtual tem conta, sessão e WebSocket próprios e envia ordens limitadas de 1 ação ao mesmo preço, alternando compra e venda. A carga pretendida é `usuários × taxa`. Após o envio, o teste espera as respostas, cancela o que restou no livro e confere se o total de dinheiro e de ações das contas foi conservado.\n")
	p("* **Tempo de resposta:** do envio da ordem à resposta `accepted` ou `error`.")
	p("* **Tempo de negociação:** do envio da ordem que provocou o negócio até a primeira notificação recebida. Inclui matching, fila e gravação em lote (até 2 s).")
	p("* **Vazão:** quantidade dividida pelo tempo do primeiro envio à última resposta ou negócio (no mínimo, o tempo de envio).\n")
	p("## Vazão\n")
	p("| # | Usuários | Ordens/s por usuário | Enviadas | Aceitas | Recusadas | Sem resposta | Conexões perdidas | Ordens aceitas/s | Negócios | Negócios/s | Consistência |")
	p("|---|---|---|---|---|---|---|---|---|---|---|---|")
	for i, x := range r.Results {
		p("| %d | %d | %g | %d | %d | %d | %d | %d | %.1f | %d | %.1f | %s |", i+1, x.Users, x.Rate, x.Sent, x.Accepted,
			x.Rejected, x.Unanswered, x.Disconnects, x.AcceptedPerSecond, x.Trades, x.TradesPerSecond, x.Check)
	}
	p("\n## Latência (ms)\n")
	p("| # | Usuários | Conexão de todos | Resposta média | p50 | p95 | p99 | máx. | Negociação média | p50 | p95 | p99 | máx. |")
	p("|---|---|---|---|---|---|---|---|---|---|---|---|---|")
	for i, x := range r.Results {
		a, t := x.Response, x.TradeLatency
		p("| %d | %d | %d | %.1f | %.1f | %.1f | %.1f | %.1f | %.1f | %.1f | %.1f | %.1f | %.1f |", i+1, x.Users, x.ConnectMillis,
			a.Mean, a.P50, a.P95, a.P99, a.Max, t.Mean, t.P50, t.P95, t.P99, t.Max)
	}
	p("\n## CPU e memória\n")
	p("Amostras durante o envio e o escoamento. Em CPU, 100%% equivale a um núcleo.\n")
	p("| # | Usuários | Componente | Amostras | CPU média | CPU máxima | Memória máxima |")
	p("|---|---|---|---|---|---|---|")
	for i, x := range r.Results {
		if len(x.Usage) == 0 {
			p("| %d | %d | não medido | 0 | — | — | — |", i+1, x.Users)
		}
		for _, u := range x.Usage {
			p("| %d | %d | %s | %d | %.1f%% | %.1f%% | %.1f MiB |", i+1, x.Users, u.Name, u.Samples, u.MeanCPU, u.MaxCPU, u.MaxMemoryM)
		}
	}
	p("\n## Comportamento observado\n")
	for _, line := range observations(r.Results) {
		p("* %s", line)
	}
	var reasons []string
	for i, x := range r.Results {
		for reason, n := range x.Reasons {
			reasons = append(reasons, fmt.Sprintf("* Cenário %d: %d × %s", i+1, n, reason))
		}
	}
	if len(reasons) > 0 {
		sort.Strings(reasons)
		p("\n## Recusas e erros\n\n%s", strings.Join(reasons, "\n"))
	}
	p("\n## Limitações\n")
	p("* Uma execução por cenário: os números variam entre execuções e máquinas.")
	p("* O gerador de carga roda na mesma máquina dos serviços quando o alvo é local, e disputa CPU com eles.")
	p("* Todas as ordens usam um único ativo e o mesmo preço; o livro não chega a ficar profundo.")
	p("* O banco acumula dados entre os cenários.")
	p("* As latências consideram só as ordens respondidas; em sobrecarga, as sem resposta ficam de fora.")
	p("\nDados completos em `resultados.json`.")
	return b.String()
}

func write(dir string, r Report) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "resultados.json"), data, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, reportName), []byte(markdown(r)), 0o644)
}
