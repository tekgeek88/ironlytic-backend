# Ironlytic password reset email

| Email setting | Value |
| --- | --- |
| Subject | Reset your Ironlytic password |
| Inbox preview | Use this one-time link to choose a new password. |
| Template alias | `ironlytic-password-reset` |

The HTML and plain-text files are two versions of the same transactional message. Both take the values below. Leave their Resend fallback fields empty so each send requires the values for that particular request.

| Variable | Resend type | Value supplied by the backend |
| --- | --- | --- |
| `RESET_URL` | `string` | Full HTTPS link to the reset page with a new, URL-encoded, single-use token. The button and the copyable link use the same URL. |
| `EXPIRY_MINUTES` | `number` | The lifetime of the issued token in whole minutes. The example uses 15. |

## Create and publish the template

From this directory, generate the JSON for Resend’s **Create Template** API. This command only prepares the request body.

```sh
jq -n --rawfile html password-reset.html --rawfile text password-reset.txt '{
  name: "Ironlytic password reset",
  alias: "ironlytic-password-reset",
  subject: "Reset your Ironlytic password",
  html: $html,
  text: $text,
  variables: [
    {key: "RESET_URL", type: "string"},
    {key: "EXPIRY_MINUTES", type: "number"}
  ]
}'
```

Submit that JSON to `POST https://api.resend.com/templates` with a template-management API key. Review the draft in Resend with an example URL, then publish it in the dashboard or through `POST /templates/{template_id}/publish`. For later edits, update and republish the same template. [Create](https://resend.com/docs/api-reference/templates/create-template) · [Publish](https://resend.com/docs/api-reference/templates/publish-template)

## Send from the reset handler

Send the following shape to `POST https://api.resend.com/emails` using a server-side Resend sending key. Use the verified Ironlytic sender, the account’s stored email, and the variable values generated for the request. The published template supplies the subject and both message bodies. [Send email](https://resend.com/docs/api-reference/emails/send-email)

```json
{
  "from": "Ironlytic <accounts@notify.ironlytic.com>",
  "to": ["lifter@example.com"],
  "template": {
    "id": "ironlytic-password-reset",
    "variables": {
      "RESET_URL": "https://staging.ironlytic.com/reset-password#token=preview-only",
      "EXPIRY_MINUTES": 15
    }
  }
}
```

Configure `RESEND_API_KEY` from the environment’s sending Secret and `PASSWORD_RESET_WEB_ORIGIN` as `https://staging.ironlytic.com` or `https://app.ironlytic.com`. The API sends from `Ironlytic <accounts@notify.ironlytic.com>`. The request endpoint is `POST /api/v1/auth/forgot-password` with an email address. Valid requests receive the same 202 response for known and unknown addresses. The email opens `/reset-password#token=…` and gives the issued token’s 15-minute lifetime. The user submits the token and new password to `POST /api/v1/auth/reset-password`. A successful reset consumes the link and revokes existing sessions in one transaction. Keep click tracking off on the Ironlytic sending domain so reset links go directly to the app. [Password reset guidance](https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html) · [Resend tracking settings](https://resend.com/docs/dashboard/domains/tracking)
