import json,re,time,sys
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
_SEQ={"n":0}
_SUMMARY_PROMPT="You MUST summarize the conversation above"
_SUMMARY_TEMPLATE=(
    "## Objective\nKeep the opencode context compact.\n"
    "## Requirements\nSummarize what the conversation established.\n"
    "## Decisions\nThe summary follows this template.\n"
    "## Work State\n### Completed\nNothing\n### Active\nThe compaction.\n### Blocked\nNothing\n"
    "## Next Move\nContinue the task.\n## Relevant Files\n\n## Important Context\nThe conversation was compacted."
)
class H(BaseHTTPRequestHandler):
    def log_message(s, *a):
        code = a[2] if len(a) > 2 else 0
        sys.stderr.write("%s %s -> %s\n" % (s.command, s.path, code))
    def _j(s,o,c=200):
        b=json.dumps(o).encode();s.send_response(c);s.send_header('content-type','application/json');s.send_header('content-length',str(len(b)));s.end_headers();s.wfile.write(b)
    def do_GET(s):
        s._j({"object":"list","data":[{"id":"mock","object":"model"}]})
    def do_POST(s):
        n=int(s.headers.get('content-length',0));req=json.loads(s.rfile.read(n) or b'{}')
        txt="MOCK-OK"
        import re
        msgs=req.get('messages',[])
        def text_of(m):
            c=m.get('content')
            return c if isinstance(c,str) else " ".join(p.get('text','') for p in (c or []) if isinstance(p,dict))
        # The command tool of the engine: "bash" or "shell", by version.
        functions=[t.get('function',{}) for t in req.get('tools',[])]
        shell=next((f for f in functions if f.get('name') in ('bash','shell')),None)
        cmd=None
        tool=None
        for i in range(len(msgs)-1,-1,-1):
            m=msgs[i]
            if m['role']=='tool': break
            if m['role']=='user':
                mm=re.search(r'RUN: (.*)',text_of(m))
                if mm: cmd=mm.group(1).strip().rstrip('"').replace('\\"','"')
                mt=re.search(r'(?m)^"?TOOL: (\S+) (\{.*\})',text_of(m))
                if mt: tool=(mt.group(1),mt.group(2).strip().replace('\\"','"'))
                break
        full_text="\n".join(text_of(m) for m in msgs)
        open('/tmp/req.log','a').write(json.dumps({"cmd":cmd,"tool":tool,"tools":[t.get('function',{}).get('name') for t in req.get('tools',[])][:40],"last":[(m['role'],text_of(m)[:(2500 if m['role']=='tool' else 300)]) for m in msgs[-3:]],"full_text":full_text})+"\n")
        # Record every request's size so a stress case can prove the context
        # (bytes and message count of the next request) got smaller after an
        # opencode compaction.
        _SEQ["n"]+=1
        is_compact = _SUMMARY_PROMPT in full_text
        # A request that carries the compaction summary (the text the mock
        # returns as the summary) in its own messages: a retry of a compacted
        # job resumes with that summary as the opening context, so the first
        # request after the retry must contain it.
        has_summary = "The conversation was compacted." in full_text
        open('/tmp/reqs.jsonl','a').write(json.dumps(
            {"seq":_SEQ["n"],"bytes":len(json.dumps(req)),"msgs":len(msgs),
             "is_compact_summary":is_compact,"has_summary":has_summary})+"\n")
        # A compaction-summary request must be answered with the template the
        # opencode program demands, else the program reports the compaction
        # failed. A request carrying WRONG_SUMMARY gets a short body instead so
        # a case can exercise the failed-compaction path.
        if is_compact:
            txt = "wrapped up" if "WRONG_SUMMARY" in full_text else _SUMMARY_TEMPLATE
        slow=re.search(r'SLOW(\d*)',json.dumps(req))  # SLOW60: 60 s, SLOW: 180 s
        if slow: time.sleep(int(slow[1] or 180))
        if "FAIL500" in json.dumps(req):
            s._j({"error": {"message": "mock-llm simulated 500", "type": "server_error"}}, 500)
            return
        if req.get('stream'):
            s.send_response(200);s.send_header('content-type','text/event-stream');s.end_headers()
            def ev(d): s.wfile.write(b"data: "+json.dumps(d).encode()+b"\n\n");s.wfile.flush()
            base={"id":"c1","object":"chat.completion.chunk","created":int(time.time()),"model":"mock"}
            if tool and any(t.get('function',{}).get('name')==tool[0] for t in req.get('tools',[])):
                ev({**base,"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_2","type":"function","function":{"name":tool[0],"arguments":tool[1]}}]},"finish_reason":None}]})
                ev({**base,"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})
            elif cmd and shell and not is_compact:
                known=(shell.get('parameters') or {}).get('properties') or {}
                args={k:v for k,v in {"command":cmd,"description":"run"}.items() if k=="command" or k in known}
                ev({**base,"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":shell["name"],"arguments":json.dumps(args)}}]},"finish_reason":None}]})
                ev({**base,"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})
            else:
                ev({**base,"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":None}]})
                ev({**base,"choices":[{"index":0,"delta":{"content":txt},"finish_reason":None}]})
                ev({**base,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})
            s.wfile.write(b"data: [DONE]\n\n")
        else:
            s._j({"id":"c1","object":"chat.completion","model":"mock","choices":[{"index":0,"message":{"role":"assistant","content":txt},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}})
ThreadingHTTPServer(('0.0.0.0',8000),H).serve_forever()
