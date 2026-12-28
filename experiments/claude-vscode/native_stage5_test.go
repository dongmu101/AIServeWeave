package main
import(
 "bytes"
 "context"
 "encoding/json"
 "fmt"
 "io"
 "net/http/httptest"
 "os"
 "path/filepath"
 "strings"
 "sync"
 "testing"
)
func TestStageFiveReplay(t *testing.T){
 if os.Getenv("AISW_REPLAY")!="1"{t.Skip()}
 root:="/private/tmp/aisw-vscode.hqq9WDNS"
 home,_:=os.UserHomeDir()
 records,err:=filepath.Glob(filepath.Join(home,".claude/projects/-private-tmp-aisw-vscode-hqq9WDNS-work/*.jsonl"))
 if err!=nil||len(records)!=2{t.Fatal("no isolated records")}
 for _,file:=range records{
 b,err:=os.ReadFile(file);if err!=nil{t.Fatal(err)}
 prompt,answer:=livePrompt,liveAnswer
 if bytes.Contains(b,[]byte("17 + 14")){prompt,answer=secondPrompt,"31 plum"}
 h:=nativeResult{hookResult:hookResult{Session:strings.TrimSuffix(filepath.Base(file),".jsonl"),Last:answer},Transcript:file}
 usage,model,err:=transcriptUsage(root,h,prompt)
 if err!=nil{t.Fatalf("replay %s: %v",answer,err)}
 t.Log(model,usage)
 }
}
func TestStageFiveUsage(t *testing.T){
 h:=nativeResult{hookResult:hookResult{Session:"a",Last:"ok"}}
 user:=`{"sessionId":"a","type":"user","message":{"content":[{"type":"text","text":"test"}]}}`+"\n"
 answer:=`{"sessionId":"a","type":"assistant","message":{"model":"claude-opus-5-6","content":[{"type":"text","text":"ok"}],"usage":{"input_tokens":2,"output_tokens":3}}}`+"\n"
 clear:=`{"sessionId":"a","type":"user","message":{"content":"<command-name>/clear</command-name>"}}`+"\n"
 for _,tc:=range []struct{name,body string;ok bool}{
 {"fresh",user+answer,true},
 {"reset",clear+user+answer,true},
 {"extra command",strings.Replace(clear,"/clear","/other",1)+user+answer,false},
 {"after",user+clear+answer,false},
 {"empty","",false},
 {"empty map","{}",false},
 {"empty parts",strings.Replace(user,`[{"type":"text","text":"test"}]`,"[]",1)+answer,false},
 {"nil content",strings.Replace(user,`[{"type":"text","text":"test"}]`,"null",1)+answer,false},
 {"history",user+user+answer,false},
 {"another session",strings.Replace(user,`"a"`,`"b"`,1)+answer,false},
 {"wrong prompt",strings.Replace(user,"test","wrong",1)+answer,false},
 {"wrong model",user+strings.Replace(answer,"claude-","other-",1),false},
 {"wrong answer",user+strings.Replace(answer,"ok","xx",1),false},
 {"wrong type",user+strings.Replace(answer,`"text"`,`"tool_use"`,1),false},
 {"missing",user,false},
 {"extra turn",user+answer+answer,false},
 {"output zero",user+strings.Replace(answer,":3",":0",1),false},
 {"negative",user+strings.Replace(answer,":2",":-1",1),false},
 {"overflow",user+strings.Replace(answer,":2",":9223372036854775808",1),false},
 {"malformed",user+answer+"{",false},
 {"oversize",user+answer+strings.Repeat(" ",1<<20),false},
 }{t.Run(tc.name,func(t *testing.T){_,_,err:=readUsage(strings.NewReader(tc.body),h,"test");if (err==nil)!=tc.ok{t.Fatal(err)}})}
}
func TestStageFiveHTTP(t *testing.T){
 const key="sample-test-key-123"
 p:=&nativePool{key:key,used:map[string]bool{livePrompt:true}}
 for _,tc:=range []struct{name,model,input string;limit,status int}{
 {"unlisted",nativeModel,"arbitrary",128,400},
 {"duplicate",nativeModel,livePrompt,128,409},
 {"other model",probeModel,livePrompt,128,400},
 {"empty",nativeModel,"",128,400},
 {"over limit",nativeModel,strings.Repeat("z",4097),128,400},
 {"zero",nativeModel,secondPrompt,0,400},
 {"limit",nativeModel,secondPrompt,127,400},
 {"canceled",nativeModel,secondPrompt,128,200},
 {"busy",nativeModel,secondPrompt,128,429},
 }{t.Run(tc.name,func(t *testing.T){
 if tc.name=="busy"{p.mu.Lock();defer p.mu.Unlock()}
 body:=fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}],"max_tokens":%d}`,tc.model,tc.input,tc.limit)
 r:=httptest.NewRequest("POST","/v1/messages",strings.NewReader(body));r.Header.Set("x-api-key",key);r.Header.Set("anthropic-version","2023-06-01")
 if tc.name=="canceled"{ctx,cancel:=context.WithCancel(r.Context());cancel();r=r.WithContext(ctx)}
 w:=httptest.NewRecorder();p.ServeHTTP(w,r)
 if w.Code!=tc.status||strings.Contains(w.Body.String(),key){t.Fatal(w.Code)}
 })}
 var wg sync.WaitGroup
 for n:=range 24 {wg.Go(func(){
 w:=httptest.NewRecorder()
 r:=httptest.NewRequest("GET","/v1/models",nil);r.Header.Set("x-api-key",key);r.Header.Set("anthropic-version","2023-06-01")
 p.failed.Store(n%2==0);p.ServeHTTP(w,r)
 if w.Code!=200&&w.Code!=503{t.Error(w.Code)}
 })}
 wg.Wait()
 for _,stream:=range []bool{false,true}{
 w:=httptest.NewRecorder();writeNative(w,stream,"ok",nativeUsage{Input:2,Output:3,Read:45,Created:101})
 b,_:=io.ReadAll(w.Result().Body)
 if !bytes.Contains(b,[]byte(`"output_tokens":3`))||!bytes.Contains(b,[]byte(`"cache_read_input_tokens":45`))||!bytes.Contains(b,[]byte(`"text":"ok"`))||stream!=bytes.Contains(b,[]byte("event: message_stop"))||!stream&&!json.Valid(b){t.Fatal("protocol")}
 }
}
