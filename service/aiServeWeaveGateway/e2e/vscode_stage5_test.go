package e2e

import (
 "bytes"
 "context"
 "encoding/json"
 "fmt"
 "io"
 "net/http"
 "net/http/httptest"
 "os"
 "os/exec"
 "path/filepath"
 "strings"
 "testing"
 "time"
 "AIServeWeave/service/aiServeWeaveGateway/httpapi"
 "AIServeWeave/service/aiServeWeaveGateway/scheduler"
)
type stageFive struct{
 BaseURL string `json:"base_url"`
 Key string `json:"api_key"`
 Model string `json:"model"`
}
func TestStageFive(t *testing.T){
 step:=os.Getenv("AISW_STAGE5")
 if step==""{t.Skip("requires explicit native probe")}
 base,err:=os.Getwd();if err!=nil{t.Fatal(err)}
 var ep stageFive
 data,err:=os.ReadFile("native-endpoint.json")
 if err!=nil||json.Unmarshal(data,&ep)!=nil||!strings.HasPrefix(ep.BaseURL,"http://127.0.0.1:")||ep.Model!="aisw-vscode-live"||len(ep.Key)<16{t.Fatal("bad endpoint")}
 pki:=newPKI(t)
 gw:=newReplicaOn(t,pki,"stage5","",0)
 defer gw.stop()
 dir:=t.TempDir()
 cert,key,ca:=pki.writeNodeIdentity(dir,"mac-mini-01")
 cfg:=fmt.Sprintf("auto_discover: false\nmetrics_addr: \"\"\nruntimes:\n  - id: live-check\n    kind: claude_vscode\n    base_url: %s\n    api_key: %q\n    models: [%s]\n",ep.BaseURL,ep.Key,ep.Model)
 path:=filepath.Join(dir,"agent.yaml")
 if err:=os.WriteFile(path,[]byte(cfg),0600);err!=nil{t.Fatal(err)}
 cmd:=exec.Command(filepath.Join(base,"agent"),"-config",path,"-gateway",gw.addr,"-registry",gw.addr,"-node-id","mac-mini-01","-ca-file",ca,"-key-file",key,"-cert-file",cert,"-config-ui-addr","127.0.0.1:0","-metrics-addr=","-auto-discover=false")
 cmd.Dir=dir
 cmd.Env=[]string{"HOME="+dir,"TMPDIR="+dir,"PATH=/usr/bin:/bin:/usr/sbin:/sbin","USER=sky"}
 var logs bytes.Buffer
 cmd.Stdout=&logs;cmd.Stderr=&logs
 if err:=cmd.Start();err!=nil{t.Fatal(err)}
 defer func(){
 cmd.Process.Signal(os.Interrupt)
 timer:=time.AfterFunc(8*time.Second,func(){cmd.Process.Kill()})
 _=cmd.Wait()
 timer.Stop()
 if t.Failed(){log:=strings.ReplaceAll(logs.String(),ep.Key,"REDACTED");t.Log(log[max(0,len(log)-1650):])}
 }()
 awaitReplicaReady(t,gw)
 info,_:=gw.server.Node("mac-mini-01")
 if len(info.Runtimes)!=1{t.Fatal("nonisolated runtime")}
 api:=httpapi.New(scheduler.New(gw.server,scheduler.Config{}),httpapi.Config{Verifier:claudeLiveVerifier{}})
 defer api.Close()
 server:=httptest.NewServer(api);defer server.Close()
 t.Logf("isolated agent PID=%d gateway=%s tunnel=%s pool=%s",cmd.Process.Pid,server.URL,gw.addr,ep.BaseURL)
 req,_:=http.NewRequestWithContext(t.Context(),"GET",server.URL+"/v1/models",nil)
 req.Header.Set("Authorization","Bearer claude-live-first")
 resp,err:=http.DefaultClient.Do(req)
 if err!=nil{t.Fatal(err)}
 b,_:=io.ReadAll(resp.Body);resp.Body.Close()
 if resp.StatusCode!=200||!bytes.Contains(b,[]byte(ep.Model)){t.Fatalf("catalogue %d %.200s",resp.StatusCode,b)}
 for _,tc:=range []struct{step,text,expected string;stream bool}{
 {"check","unapproved text","",false},
 {"first","Compute 19 + 23. Reply only with the number followed by a space and the word kiwi. No tools or explanation.","42 kiwi",false},
 {"second","Compute 17 + 14. Reply only with the number followed by a space and the word plum. No tools or explanation.","31 plum",true},
 {"cancel","List the integers 1 through 80, separated by single spaces. No tools or explanation.","",false},
 }{
 if tc.step!=step && !(step=="both"&&(tc.step=="first"||tc.step=="second")){continue}
 func(){
 ctx,cancel:=context.WithTimeout(t.Context(),95*time.Second);defer cancel()
 raw,_:=json.Marshal(map[string]any{"model":ep.Model,"max_tokens":128,"messages":[]map[string]string{{"role":"user","content":tc.text}},"stream":tc.stream})
 r,_:=http.NewRequestWithContext(ctx,"POST",server.URL+"/v1/messages",bytes.NewReader(raw))
 r.Header.Set("Content-Type","application/json");r.Header.Set("x-api-key","claude-live-first");r.Header.Set("anthropic-version","2023-06-01")
 if tc.step=="cancel"{
 old,_:=os.ReadFile("native.err")
 go func(){for n:=0;n<600;n++{if ctx.Err()!=nil{return};now,_:=os.ReadFile("native.err");if bytes.Count(now,[]byte(" submitted"))>bytes.Count(old,[]byte(" submitted")){cancel();return};time.Sleep(40*time.Millisecond)}}()
 }
 start:=time.Now()
 resp,err:=http.DefaultClient.Do(r)
 if tc.step=="cancel"{
 if err==nil{resp.Body.Close();t.Fatal("completed before cancel")}
 if ctx.Err()!=context.Canceled{t.Fatal("no cancellation signal")}
 for n:=0;n<125;n++{b,_:=os.ReadFile("native.err");if bytes.Contains(b,[]byte("UI stopped: context canceled")){t.Log("plugin stop confirmed",time.Since(start));return};time.Sleep(150*time.Millisecond)}
 t.Fatal("no UI stop evidence")
 }
 if err!=nil{t.Fatal(err)}
 defer resp.Body.Close()
 b,err:=io.ReadAll(resp.Body);if err!=nil{t.Fatal(err)}
 if tc.step=="check"{if resp.StatusCode!=400{t.Fatalf("unexpected check response %d",resp.StatusCode)};t.Log("mTLS discovery + non-allowlisted request rejected");return}
 if resp.StatusCode!=200{t.Fatalf("failed HTTP %d %.240s",resp.StatusCode,b)}
 text:="";stop:=false;events:=0;output:=0
 for _,line:=range bytes.Split(b,[]byte("\n")){
 if tc.stream&&!bytes.HasPrefix(line,[]byte("data:")){continue}
 line=bytes.TrimSpace(bytes.TrimPrefix(line,[]byte("data:")))
 if len(line)==0{continue}
 var e struct{Type string;Delta struct{Text string};Content []struct{Text string};Usage struct{Output int `json:"output_tokens"`}}
 if err=json.Unmarshal(line,&e);err!=nil{t.Fatal(err)}
 events++;output+=e.Usage.Output
 for _,block:=range e.Content{text+=block.Text}
 text+=e.Delta.Text;if e.Type=="message_stop"{stop=true}
 }
 if strings.TrimSpace(text)!=tc.expected||tc.stream&&!stop||output<1{t.Fatalf("mismatch length=%d events=%d stop=%t usage=%d",len(text),events,stop,output)}
 t.Logf("%s response=%q events=%d output=%d latency=%s",tc.step,text,events,output,time.Since(start))
 }()
 }
}
