export default {
  fetch(request) {
    const url = new URL(request.url);
    if (url.pathname === "/redirect") {
      return Response.redirect(new URL("/ok", url), 302);
    }
    return new Response("ok");
  },
};
