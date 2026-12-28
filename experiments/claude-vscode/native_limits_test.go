package main
import("bytes";"context";"encoding/json";"errors";"fmt";"io";"net/http/httptest";"os";"path/filepath";"strings";"testing";"time")
func TestNativeBounds(t *testing.T){
 for _,tc:=range []struct{name,model string;length,limit int;valid bool}{
 {"byte",nativeModel,1,1,true},
 {"full",nativeModel,4096,4096,true},
 {"too long",nativeModel,4097,4096,false},
 {"empty",nativeModel,0,1,false},
 {"zero",nativeModel,1,0,false},
 {"negative",nativeModel,1,-1,false},
 {"over",nativeModel,1,4097,false},
 {"too big",nativeModel,65537,128,false},
 {"mismatch",probeModel,1,1,false},
 }{t.Run(tc.name,func(t *testing.T){
 s:=strings.Repeat("w",tc.length)
 b:=fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":[{"type":"text","text":%q}]}],"max_tokens":%d}`,tc.model,s,tc.limit)
 r:=httptest.NewRequest("POST","/v1/messages",strings.NewReader(b));_,text,err:=parseInput(r,nativeModel);if(err==nil)!=tc.valid||tc.valid&&text!=s{t.Fatal(err)}
 })}
 for _,tc:=range []struct{name,path,key,version,hop string;status int}{
 {"wrong path","/invalid","key","2023-06-01","",404},
 {"bad key","/v1/models","wrong","2023-06-01","",401},
 {"version","/v1/models","key","other","",400},
 {"loop","/v1/models","key","2023-06-01","1",508},
 {"models","/v1/models","key","2023-06-01","",200},
 }{t.Run(tc.name,func(t *testing.T){w:=httptest.NewRecorder();r:=httptest.NewRequest("GET",tc.path,nil);r.Header.Set("x-api-key",tc.key);r.Header.Set("anthropic-version",tc.version);if tc.hop!=""{r.Header.Set(hopHeader,tc.hop)}
 p:=&pool{key:"key"};p.healthy.Add(1);p.ServeHTTP(w,r)
 if w.Code!=tc.status||strings.Contains(w.Body.String(),probeModel)!=(w.Code==200){t.Fatal(w.Code)}
 })}
}
func TestNativeInterrupt(t *testing.T){
 for _,tc:=range []struct{name,result string;want error}{
 {"timeout","stopped",context.DeadlineExceeded},
 {"cancel","stopped",context.Canceled},
 {"broken browser","",io.EOF},
 }{
 t.Run(tc.name,func(t *testing.T){
 dir:=t.TempDir();if err:=os.Mkdir(filepath.Join(dir,"proof"),0700);err!=nil{t.Fatal(err)}
 var buf bytes.Buffer
 s:=&session{send:json.NewEncoder(&buf),receive:json.NewDecoder(strings.NewReader(`"stopped"`))}
 if tc.result==""{s.receive=json.NewDecoder(strings.NewReader(""))}
 p:=&nativePool{root:dir,client:s}
 ctx,cancel:=context.WithTimeout(t.Context(),50*time.Millisecond);defer cancel()
 if tc.name=="cancel"{time.AfterFunc(10*time.Millisecond,cancel)}
 _,_,err:=p.execute(ctx,livePrompt,liveAnswer)
 if !errors.Is(err,tc.want)||!strings.Contains(buf.String(),`"op":"stop"`){t.Fatal(err)}
 })
 }
 if _,_,err:=transcriptUsage(t.TempDir(),nativeResult{},"");err==nil{t.Fatal("empty proof accepted")}
 if err:=nativeHook(strings.NewReader("{}"));err==nil{t.Fatal("zero event")}
}
func TestNativeMockBusy(t *testing.T){
 p:=&pool{key:"key",ready:make(chan *slot)}
 body:=fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hi"}],"max_tokens":1}`,probeModel)
 w:=httptest.NewRecorder();r:=httptest.NewRequest("POST","/v1/messages",strings.NewReader(body))
 r.Header.Set("x-api-key","key");r.Header.Set("anthropic-version","2023-06-01");p.ServeHTTP(w,r)
 if w.Code!=429{t.Fatal(w.Code)}
}
