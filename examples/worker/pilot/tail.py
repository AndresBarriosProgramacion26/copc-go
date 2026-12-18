import sys,json
from urllib.parse import urlsplit
buf=''
for line in sys.stdin:
    if not buf and not line.lstrip().startswith('{'):
        continue
    buf += line
    try:
        event=json.loads(buf)
    except json.JSONDecodeError:
        if len(buf) > 2_000_000:
            buf=''
        continue
    buf=''
    path=urlsplit(event.get("event",{}).get("request",{}).get("url","")).path
    logs=[]
    for item in event.get("logs",[]):
        for msg in item.get("message",[]):
            if isinstance(msg,str):
                try: value=json.loads(msg)
                except json.JSONDecodeError: continue
                if isinstance(value,dict) and value.get("pilot"):
                    logs.append(value)
    # Whitelist only outcome, numeric runtime measurements, case and the
    # wrapper's own structured log records. No request headers.
    safe={"case":path.rsplit("/",1)[-1],"outcome":event.get("outcome"),"eventTimestamp":event.get("eventTimestamp"),
          "cpuTime":event.get("cpuTime"),"wallTime":event.get("wallTime"),
          "cpuTimeMs":event.get("cpuTimeMs"),"wallTimeMs":event.get("wallTimeMs"),
          "exceptions":len(event.get("exceptions",[])), "logs":logs}
    print(json.dumps(safe,separators=(",",":")),flush=True)
