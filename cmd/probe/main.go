package main

import (
 "fmt"
 "os"
 "runtime"
 "time"
)

func main() {
 fmt.Printf("netbird-probe: go=%s os=%s arch=%s pid=%d pagesize=%d gomaxprocs=%d\n",
  runtime.Version(),runtime.GOOS,runtime.GOARCH,os.Getpid(),os.Getpagesize(),runtime.GOMAXPROCS(0))
 now:=time.Now().UTC().Format(time.RFC3339)
 fmt.Printf("netbird-probe: time=%s\n",now)
 if err:=os.MkdirAll("/data/netbird",0700);err!=nil {fmt.Printf("mkdir: %v\n",err);os.Exit(1)}
 f,err:=os.OpenFile("/data/netbird/probe.log",os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600)
 if err!=nil {fmt.Printf("open: %v\n",err);os.Exit(1)}
 fmt.Fprintf(f,"probe completed %s\n",now)
 if err=f.Close();err!=nil {fmt.Printf("close: %v\n",err);os.Exit(1)}
 fmt.Println("netbird-probe: success")
}
