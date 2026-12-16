# A COPC query in a Cloudflare Worker

A Worker, in Go, that answers queries from an R2 bucket: only the hierarchy pages and
node chunks a query reaches are read, and nodes decode one after another in the single
thread a Worker has.

```sh
npm install
./build.sh
npx wrangler r2 object put copc-files/autzen.copc.laz --file autzen.copc.laz --local
npx wrangler dev --local
curl 'http://localhost:8787/query?key=autzen.copc.laz&minx=637000&miny=851000&maxx=638000&maxy=852000&resolution=1'
```

```json
{"points":659424,"classification":{"0":169429,"2":468513,"5":5931,"6":12179,...},"min_z":415.49,"max_z":598.15,"requests":22,"bytes_read":16912765,"ms":1108}
```

That answer came from Cloudflare's own runtime, workerd, with wrangler's simulation of
R2 on an Apple M1: 659,424 points, the count PDAL's `readers.copc` gives for the same
bounds and resolution, from 17 MB of an 81 MB file, at about 0.6 million points a second
with X, Y, Z and classification decoded. The module is 8.8 MB, 2.4 MB gzipped.

It has not been deployed against a real bucket. `npm run deploy` does that, with a bucket
named as in `wrangler.toml`. `MAX_POINTS` keeps a query within the memory of a Worker.
