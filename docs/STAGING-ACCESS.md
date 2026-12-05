# Private access to Ironlytic staging

The two pilot hosts are `staging.ironlytic.com` and `api.staging.ironlytic.com`. Their GitOps Ingress definitions route traffic to services. The homelab's Nginx Proxy Manager (NPM) handles the external access decision.

## Verify or apply the edge rule

1. From the management LAN, open NPM and inspect **Hosts → Proxy Hosts**. Check the **Access** setting on both exact staging hosts. If both are already restricted to the intended pilot network or identities, verify the rule with the two network checks below.
2. If a staging host is public, use **Access Lists** to create or select an Ironlytic pilot list. On the **Access** tab, put the permitted trusted-device or WireGuard client addresses before **Deny all**. Use client addresses actually observed by the trusted edge. An allow rule for the shared reverse proxy or CDN source can admit every visitor through that proxy. If the edge cannot distinguish clients, resolve client identity at the edge before enabling the pilot.
3. On each of the two dedicated staging proxy hosts, select the list and save. When several unrelated names share a proxy host, split out the two Ironlytic staging names before applying a pilot rule. Keep origin/ingress paths private to the intended networks. A path directly reachable from the internet needs equivalent access control.

## Check both network paths

Use a private browser window or fresh URLs to avoid a cached landing page.

| From | Web host, `/login` | API host, `/readyz` |
| --- | --- | --- |
| Trusted LAN or authorized WireGuard client | Ironlytic sign-in page | After rollout, HTTP 200 and JSON with database up |
| Cellular, Wi-Fi off and VPN off | NPM denies the request | NPM denies the request |

With NPM IP rules, both denied responses should be HTTP 403. An nginx 503 on the API indicates a broken upstream and cannot establish the access rule. Before rollout, an authorized-network 503 can distinguish that upstream failure from an explicit 403 on the untrusted network; also confirm the access policy on both proxy hosts. Where an existing VPN-only route drops connections, verify the routing policy and allowed/denied behavior from the two networks.

During final hosted QA, check that the permitted phone can sign in and reach the API through the browser. A signed-out request to `/api/v1/workouts` from the allowed network should return application JSON with HTTP 401. Keep the API's CORS origin set to the web staging origin. CORS preflight runs without credentials, so a separate HTTP Basic challenge on the API can prevent normal browser requests. [MDN CORS guide](https://developer.mozilla.org/en-US/docs/Web/HTTP/Guides/CORS#preflight_requests_and_credentials)

Once both hosts pass the access check, use the staging provisioner to publish the pilot activation marker and database bindings. The marker records the operator check. NPM or the independently verified equivalent gate enforces access.
