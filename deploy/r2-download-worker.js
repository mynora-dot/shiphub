// Bind this Worker to the delivery hostname and supply R2_API_ORIGIN and R2_BUCKET.
export default {
  async fetch(request, env) {
    if (request.method !== "GET") return new Response(null, { status: 405 });

    const incoming = new URL(request.url);
    if (!incoming.pathname.startsWith(`/${env.R2_BUCKET}/`) ||
        !incoming.searchParams.has("X-Amz-Signature")) {
      return new Response(null, { status: 403 });
    }

    const origin = new URL(env.R2_API_ORIGIN);
    if (origin.protocol !== "https:" || !origin.hostname.endsWith(".r2.cloudflarestorage.com") ||
        origin.username || origin.password) {
      return new Response(null, { status: 503 });
    }
    origin.pathname = incoming.pathname;
    origin.search = incoming.search;

    const headers = new Headers();
    for (const key of ["Range", "If-Range", "If-Match", "If-None-Match", "If-Modified-Since"]) {
      const value = request.headers.get(key);
      if (value) headers.set(key, value);
    }
    const upstream = await fetch(origin, {
      headers,
      redirect: "manual",
      cf: { cacheEverything: false, cacheTtl: 0 },
    });
    const response = new Response(upstream.body, upstream);
    response.headers.set("Cache-Control", "private, no-store");
    return response;
  },
};
