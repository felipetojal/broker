package main

import (
	"encoding/json"
	"html/template"
	"os"
)

func writeHTML(path string, r report) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	page, err := template.New("report").Parse(reportPage)
	if err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	// encoding/json escapes '<', preventing a value from closing the script tag.
	err = page.Execute(f, template.JS(b))
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

const reportPage = `<!doctype html>
<html lang="pt-BR"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Comparação de agentes</title>
<style>
body{font:15px system-ui;background:#f3f5f8;color:#182639;max-width:1250px;margin:auto;padding:28px}h1{margin:4px 0}p{color:#526177;line-height:1.6}.card{background:white;border:1px solid #dce3ec;border-radius:12px;padding:20px;margin:18px 0}.charts{display:grid;grid-template-columns:1fr 1fr;gap:18px}.charts .card{margin:0}svg{width:100%;height:auto}.bad{color:#a42424}table{width:100%;border-collapse:collapse;font-size:13px}td,th{padding:10px;text-align:left;border-bottom:1px solid #e6ebf1;white-space:nowrap}th{background:#f8fafc}.scroll{overflow:auto;max-height:440px}select{padding:8px;margin:8px;border:1px solid #ccd5e1;border-radius:7px}.legend{display:flex;gap:14px;flex-wrap:wrap;font-size:12px}.note{font-size:13px}small{color:#526177}@media(max-width:760px){.charts{grid-template-columns:1fr}body{padding:14px}}</style>
<h1>Comparação de agentes</h1><p id="meta"></p><div id="status" class="card"></div>
<section class="card"><h3>Resultados por estratégia</h3><p>Médias por agente. O desvio do retorno é a dispersão entre contas desta execução; não é intervalo de confiança nem prova de superioridade.</p><div class="scroll"><table><thead><tr><th>Estratégia</th><th>Agentes</th><th>Retorno médio</th><th>Desvio do retorno</th><th>Resultado médio</th><th>Excedente médio</th><th>Queda máxima média</th><th>Comprou / vendeu</th><th>Aceitas / rejeitadas / canceladas</th></tr></thead><tbody id="groups"></tbody></table></div></section>
<div class="charts">
<section class="card"><h3>Retorno médio por estratégia (%)</h3><p>Patrimônio marcado a mercado em relação ao patrimônio inicial. Inclui todos os agentes de cada grupo.</p><svg id="group-return" viewBox="0 0 560 280"></svg></section>
<section class="card"><h3>Excedente médio sobre manter a carteira</h3><p>Patrimônio menos o valor que a mesma carteira inicial teria sem negociar. Unidades monetárias do motor.</p><svg id="group-excess" viewBox="0 0 560 280"></svg></section>
</div>
<div class="card"><label>Detalhar <select id="agent"></select></label><div class="legend" id="legend"></div></div>
<div class="charts">
<section class="card"><h3>Retorno por agente (%)</h3><p>O filtro abaixo detalha indivíduos; a comparação de grupos acima permanece completa.</p><svg id="pnl" viewBox="0 0 560 280"></svg></section>
<section class="card"><h3>Posição no ativo</h3><p>Ações totais, incluindo as reservadas.</p><svg id="stock" viewBox="0 0 560 280"></svg></section>
<section class="card"><h3>Preço de avaliação</h3><p>Preço mais recente observado. Antes do primeiro trade, usa a referência configurada.</p><svg id="price" viewBox="0 0 560 280"></svg></section>
<section class="card"><h3>Ordens por agente</h3><p>Aceitas, rejeitadas e canceladas não são categorias exclusivas: uma aceita pode depois ser cancelada parcialmente.</p><svg id="orders" viewBox="0 0 560 280"></svg></section>
</div>
<section class="card"><h3>Métricas do livro — <span id="market-ticker"></span></h3>
<p id="market-status"></p>
<p>Fotografias HTTP aproximadamente a cada segundo, coletadas uma vez por ativo. O eixo temporal usa o recebimento no runner; os horários de observação do motor estão no JSON e no market.csv. Valores em unidades de preço do motor (centavos, se esse for o contrato adotado). Não substituímos valores ausentes por zero.</p>
<div class="legend"><span style="color:#2563eb">● Melhor bid</span><span style="color:#db2777">● Melhor ask</span><span style="color:#059669">● Mid-price</span><span style="color:#d97706">● Último negócio</span></div>
<div class="charts">
<section><h3>Bid, ask, mid e último negócio</h3><svg id="market-quotes" viewBox="0 0 560 280"></svg></section>
<section><h3>Spread: ask − bid</h3><svg id="market-spread" viewBox="0 0 560 280"></svg></section>
</div>
<p class="note">Ausência e falhas interrompem as linhas. Os degraus entre amostras válidas são uma representação da amostragem; mudanças intermediárias podem não ter sido capturadas. O último negócio é o informado pelo motor: se vier de ob.Trades, pode anteceder o commit financeiro.</p>
<div class="scroll"><table><thead><tr><th>Recebimento</th><th>Observação no motor</th><th>Bid</th><th>Ask</th><th>Spread</th><th>Mid</th><th>Último negócio</th><th>Situação</th></tr></thead><tbody id="market-rows"></tbody></table></div>
<p class="note">Últimas 200 consultas na tabela; histórico completo no report.json e market.csv. Falhas na coleta são independentes do status de reconciliação financeira.</p>
</section>
<section class="card"><h3>Carteiras finais</h3><div class="scroll"><table><thead><tr><th>Agente</th><th>Estratégia</th><th>Saldo total</th><th>Ações</th><th>Comprou / vendeu</th><th>Retorno</th><th>Excedente</th><th>Queda máxima</th></tr></thead><tbody id="accounts"></tbody></table></div></section>
<section class="card"><h3>Histórico de decisões, sinais e respostas</h3><p>Últimos 1.000 eventos do filtro. O JSONL e o CSV contêm o histórico completo, com referência, preço observado, variação e limiar.</p><div class="scroll"><table><thead><tr><th>Horário</th><th>Agente / estratégia</th><th>Evento</th><th>Ordem / trade</th><th>Sinal observado</th><th>Motivo</th></tr></thead><tbody id="events"></tbody></table></div></section>
<p class="note">Reversion compra após queda e vende após alta na janela configurada. Momentum compra após alta e vende após queda. Ambos podem aguardar por aquecimento, falta de dados, cooldown ou limites de recursos. Random sorteia lado, preço e quantidade. Não há garantia de execução ou lucro.</p>
<p class="note">Resultado marcado a mercado não equivale a lucro realizado. Não inclui taxas, dividendos nem venda forçada final. Queda máxima é medida nas amostras do experimento, não em cada instante intermediário. Uma única execução e poucos agentes não permitem concluir qual estratégia é melhor; o resultado depende dos parâmetros e dos demais participantes.</p>
<script>const report={{.}};
const colors=['#2563eb','#db2777','#059669','#d97706','#7c3aed','#0891b2'];
const groupColor={random:'#2563eb',reversion:'#db2777',momentum:'#059669',zscore:'#7c3aed'};
const num=x=>Number(x).toLocaleString('pt-BR',{maximumFractionDigits:3});
const el=id=>document.getElementById(id);
const accounts=report.accounts||[],samples=report.samples||[],events=report.events||[],groups=report.groups||[],results=report.results||[];
const resultMap=new Map(results.map(r=>[r.agent,r]));
const initial=a=>Number(a.initial_cash)+Number(a.initial_stock)*Number(report.config.reference);
const mode=a=>a.strategy||'random';
el('meta').textContent=report.config.run_id+' · '+report.config.ticker+' · modo '+report.config.strategy+' · '+report.config.agents+' agentes · '+report.decision_count+' decisões · '+report.skipped+' esperas';
el('status').textContent=report.status+(report.error?' — '+report.error:'')+' · Trades do ativo: '+(report.trades||[]).length+' · Próprios observados primeiro via recibo: '+report.trades_observed_via_db;
if(report.status!=='CONCLUIDO_E_RECONCILIADO')el('status').classList.add('bad');
function row(target,values){const tr=document.createElement('tr');for(const v of values){const td=document.createElement('td');td.textContent=v;tr.append(td)}el(target).append(tr)}
for(const g of groups)row('groups',[g.strategy,g.agents,num(g.mean_return_pct)+'%',num(g.return_std_dev_pct)+' p.p.',num(g.mean_pnl),num(g.mean_excess_pnl),num(g.mean_max_drawdown_pct)+'%',g.bought+' / '+g.sold,g.accepted+' / '+g.rejected+' / '+g.canceled]);
function option(value,label){const o=document.createElement('option');o.value=value;o.textContent=label;el('agent').append(o)}option('','Todos');accounts.forEach(a=>option(a.id,a.id+' · '+mode(a)));
function node(tag,attrs,parent,text){const n=document.createElementNS('http://www.w3.org/2000/svg',tag);for(const [k,v]of Object.entries(attrs))n.setAttribute(k,v);if(text!==undefined)n.textContent=text;parent.append(n);return n}
function chart(id,series,step=false){const svg=el(id);svg.replaceChildren();
 const valid=p=>p.value!==null&&p.value!==undefined&&Number.isFinite(p.value)&&Number.isFinite(Date.parse(p.time));
 const all=series.flatMap(s=>s.points).filter(valid);if(!all.length){node('text',{x:40,y:140},svg,'Sem valores disponíveis');return}
 const start=Date.parse(report.started),end=series.flatMap(s=>s.points).reduce((m,p)=>Number.isFinite(Date.parse(p.time))?Math.max(m,Date.parse(p.time)):m,start+1);
 let lo=all.reduce((m,p)=>Math.min(m,p.value),Infinity),hi=all.reduce((m,p)=>Math.max(m,p.value),-Infinity);if(lo===hi){lo-=1;hi+=1}const pad=(hi-lo)*.08;lo-=pad;hi+=pad;
 const x=t=>65+(Date.parse(t)-start)/(end-start)*470,y=v=>230-(v-lo)/(hi-lo)*200;
 for(let i=0;i<=4;i++){const yy=30+i*50;node('line',{x1:65,x2:535,y1:yy,y2:yy,stroke:'#e5eaf1'},svg);node('text',{x:58,y:yy+4,'text-anchor':'end','font-size':10,fill:'#526177'},svg,num(hi-(hi-lo)*i/4))}
 node('text',{x:65,y:255,'font-size':11},svg,'0s');node('text',{x:535,y:255,'text-anchor':'end','font-size':11},svg,num((end-start)/1000)+'s');
 series.forEach((s,i)=>{const color=s.color||colors[i%colors.length];let segment=[];
  function flush(){if(!segment.length)return;if(segment.length===1){const point=node('circle',{cx:x(segment[0].time),cy:y(segment[0].value),r:3,fill:color},svg);node('title',{},point,s.name)}else{let coords=[];segment.forEach((p,j)=>{if(step&&j)coords.push(x(p.time)+','+y(segment[j-1].value));coords.push(x(p.time)+','+y(p.value))});const line=node('polyline',{points:coords.join(' '),fill:'none',stroke:color,'stroke-width':2},svg);node('title',{},line,s.name)}segment=[]}
  for(const p of s.points){if(valid(p))segment.push(p);else flush()}flush();
  if(series.length<=3&&s.points.some(valid))node('text',{x:65+i*155,y:15,'font-size':11,fill:color},svg,s.name)
 });
}
function meanSeries(key){return groups.map(g=>{const aggregate=new Map();for(const a of accounts.filter(a=>mode(a)===g.strategy)){for(const s of samples.filter(s=>s.agent===a.id)){const init=initial(a);const value=key==='return'?(Number(s.equity)-init)/init*100:Number(s.equity)-Number(a.initial_cash)-Number(a.initial_stock)*Number(s.mark);const p=aggregate.get(s.time)||{time:s.time,sum:0,n:0};p.sum+=value;p.n++;aggregate.set(s.time,p)}}return{name:g.strategy,color:groupColor[g.strategy],points:[...aggregate.values()].map(p=>({time:p.time,value:p.sum/p.n}))}})}
chart('group-return',meanSeries('return'));chart('group-excess',meanSeries('excess'));
function agentSeries(key,selected){return accounts.filter(a=>!selected||a.id===selected).map((a,i)=>({name:a.id,color:colors[accounts.indexOf(a)%colors.length],points:samples.filter(s=>s.agent===a.id).map(s=>({time:s.time,value:key==='return'?(Number(s.equity)-initial(a))/initial(a)*100:Number(s[key])}))}))}
const marketSamples=report.market_samples||[];
const marketValue=(s,key)=>s.available!==false&&s[key]!==null&&s[key]!==undefined&&Number.isFinite(Number(s[key]))?Number(s[key]):null;
const marketSeries=(key,name,color)=>({name,color,points:marketSamples.map(s=>({time:s.received_at,value:marketValue(s,key)}))});
el('market-ticker').textContent=report.config.ticker||'';
const collectionFailures=marketSamples.filter(s=>s.collection_error).length;
const unavailable=marketSamples.filter(s=>!s.collection_error&&s.available===false).length;
const withQuotes=marketSamples.filter(s=>marketValue(s,'bid')!==null||marketValue(s,'ask')!==null).length;
const firstFailure=marketSamples.find(s=>s.collection_error);
el('market-status').textContent=marketSamples.length?marketSamples.length+' consultas · '+withQuotes+' com bid ou ask · '+unavailable+' snapshots indisponíveis · '+collectionFailures+' falhas de coleta'+(firstFailure?' · Primeira falha: '+firstFailure.collection_error:''):'Nenhuma consulta de métricas registrada. Verifique /market/metrics no motor.';
if(collectionFailures||!marketSamples.length)el('market-status').classList.add('bad');
chart('market-quotes',[marketSeries('bid','Bid','#2563eb'),marketSeries('ask','Ask','#db2777'),marketSeries('mid_price','Mid','#059669'),marketSeries('last_price','Último negócio','#d97706')],true);
chart('market-spread',[marketSeries('spread','Spread','#7c3aed')],true);
const optional=v=>v===null?'—':num(v);
const stamp=t=>t&&!t.startsWith('0001-')?new Date(t).toLocaleTimeString('pt-BR'):'—';
for(const s of marketSamples.slice(-200).reverse())row('market-rows',[stamp(s.received_at),stamp(s.observed_at),...['bid','ask','spread','mid_price','last_price'].map(k=>optional(marketValue(s,k))),s.collection_error||s.reason||(s.available?'Coletado':'Indisponível')]);
function render(){const selected=el('agent').value;chart('pnl',agentSeries('return',selected));chart('stock',agentSeries('stock',selected));const one=accounts[0];chart('price',one?[{name:'Preço',color:'#334155',points:samples.filter(s=>s.agent===one.id).map(s=>({time:s.time,value:Number(s.mark)}))}]:[]);
 el('legend').replaceChildren();accounts.forEach((a,i)=>{if(selected&&selected!==a.id)return;const span=document.createElement('span');span.style.color=colors[i%colors.length];span.textContent='● '+a.id+' · '+mode(a);el('legend').append(span)});
 const svg=el('orders');svg.replaceChildren();const list=accounts.filter(a=>!selected||a.id===selected);const max=Math.max(1,...list.flatMap(a=>[a.accepted,a.rejected,a.canceled]));const barColors=['#2563eb','#dc2626','#d97706'];const names=['Aceitas','Rejeitadas','Canceladas'];
 list.forEach((a,i)=>{const w=470/Math.max(1,list.length),xx=65+i*w;[a.accepted,a.rejected,a.canceled].forEach((v,j)=>{const h=v/max*170;const rect=node('rect',{x:xx+j*w/4,y:215-h,width:Math.max(2,w/5),height:h,fill:barColors[j]},svg);node('title',{},rect,a.id+' · '+names[j]+': '+v)});node('text',{x:xx,y:235,'font-size':10},svg,a.id.slice(-8))});names.forEach((name,i)=>node('text',{x:65+i*145,y:265,fill:barColors[i],'font-size':11},svg,name));
 el('accounts').replaceChildren();for(const a of list){const r=resultMap.get(a.id);row('accounts',[a.id,mode(a),num(a.cash),num(a.stock),a.bought+' / '+a.sold,r?num(r.return_pct)+'%':'—',r?num(r.excess_pnl):'—',r?num(r.max_drawdown_pct)+'%':'—'])}
 el('events').replaceChildren();for(const e of events.filter(e=>!selected||e.agent===selected||e.trade&&(e.trade.id_buy===selected||e.trade.id_sell===selected)).slice(-1000).reverse()){const o=e.order,t=e.trade,d=e.decision;const desc=o?o.id+' · '+(o.cancel?'cancelar':o.type===1?'comprar':'vender')+' '+o.quantity+' @ '+o.price:t?t.id_trade+' · '+t.quantity+' @ '+t.price:e.order_id||e.status||'';const signal=d?(d.window_ready?'ref '+d.baseline_price+' → '+d.observed_price+' · '+num(d.change_pct)+'% / limiar '+num(d.threshold_pct)+'% · '+d.signal:'janela ou dado de mercado indisponível'):'';row('events',[new Date(e.time).toLocaleTimeString('pt-BR'),(e.agent||'mercado')+(e.strategy?' · '+e.strategy:''),e.kind,desc,signal,e.reason||e.status||''])}
}el('agent').addEventListener('change',render);render();
</script></html>`
