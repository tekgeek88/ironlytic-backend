# Ironlytic staging pilot

The existing GitOps applications deploy the web client at `https://staging.ironlytic.com` and the API at `https://api.staging.ironlytic.com`. PostgreSQL, the API and the web client must all run independently of the developer's Mac. The production landing page has a separate Argo application.

## Provision the pilot

1. The pilot uses the existing k3s cluster. Verify the edge access rule for the web and API hostnames from an authorized network and an uninvited device. Follow [Private access to Ironlytic staging](STAGING-ACCESS.md).
2. On the operator’s Mac, use a Kubernetes context trusted by the k3s API at `10.10.30.33:6443`. Provisioning needs read access to the namespace and existing backend Deployment, and read/create access to the three pilot objects in `ironlytic-backend-staging`. The verified SSH alias `postgres` must reach `10.10.30.29` and allow noninteractive `sudo -u postgres psql`. Database administrator credentials stay on the host. PostgreSQL must support TLS and pgcrypto and accept the cluster’s connections.
3. Run `python3 scripts/provision-staging.py check` for a read-only check of the target. After completing the private-access checks on both networks, run the provisioning entrypoint from the backend repository:

   ```sh
   python3 scripts/provision-staging.py prepare --private-access-verified
   ```

   This creates an empty sibling database `ironlytic_staging_pilot`, migration owner `ironlytic_staging_pilot_owner`, and restricted login `ironlytic_staging_pilot_app`. The provisioner generates credentials into immutable Secrets `ironlytic-backend-staging-pilot-migration` and `ironlytic-backend-staging-pilot-runtime`. Last, it publishes `ironlytic-backend-staging-pilot-config` with non-secret settings and the activation marker. Repeating the command preserves existing credentials and pilot records. Unrelated or unmarked resources stop the command. If database creation was interrupted before the database could be marked, inspect the new database and owner on the staging host before recovery.
4. To prepare the isolated database while private-access verification is pending, run the same `prepare` command without `--private-access-verified`. On first installation that leaves the gate ConfigMap unpublished and prevents the migration Job from running. The current staging Deployment continues to reference its original database settings until GitOps promotion. The old staging database and the Mac development database are outside the provisioner's write scope.
5. Supply the existing web overlay’s ConfigMap with `ENV=staging` and its referenced Secret with only web-appropriate values. The new backend ConfigMap selects the pilot DB, requires PostgreSQL TLS encryption, sets secure session cookies, and allows the staging web origin. If hostname/CA verification is required for database connections, install the corresponding trusted CA and select verified TLS before promotion.

## Release in order

- A push to the backend repository's `staging` branch runs the Go test/build workflow against disposable PostgreSQL, publishes matching `staging-<sha>` API/migration images, and updates only `apps/ironlytic/backend/overlays/staging` in `tekgeek88/argocd-apps`. The Docker Hub credentials and GitOps repository write token must be supplied to GitHub Actions.
- On the first release, the workflow applies `docs/staging-gitops.patch` and both new image references in the same GitOps commit. The patch moves runtime and migration credentials into separate Secrets and adds the API readiness probe. If GitOps has drifted, reconcile the patch against its current staging overlay before retrying.
- Argo runs the migration image as a PreSync Job. The job applies migrations and then grants the runtime login access to the required objects. A failed Job stops the new API rollout. If Argo has already recorded a failed sync while prerequisites were missing, retry the staging sync after the access check and provisioning succeed. The restricted API validates its role and row-policy configuration at startup. Wait for `ironlytic-backend-staging` to be Synced/Healthy and the API readiness check to succeed.
- Then push the web repository's `staging` branch. Its tests/build run before image publication and the web overlay update. Wait for `ironlytic-web-staging` to be Synced/Healthy. Verify from a phone with two synthetic accounts: create a private exercise, complete two of three routine targets, inspect Statistics, then check that the second account cannot find the first account's exercise or session.
- For failed migrations, inspect the Job and migration version before retrying. An image rollback does not rewind data. Use the rehearsed database recovery plan if schema compatibility requires it.

This procedure uses branch pushes. The legacy backend production tag workflow references QME images and paths and requires a separate correction and verification before any production tagging.
