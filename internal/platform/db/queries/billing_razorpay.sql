-- name: SetRazorpayCustomerID :exec
-- Bind an account to Razorpay's customer, ONCE, when it first transacts.
-- IS NULL, so this writes a binding and never REPLACES one (same security
-- property as SetStripeCustomerID in billing_customer.sql: a webhook naming
-- somebody else's account must not be able to repoint this account's billing).
UPDATE users
SET razorpay_customer_id = sqlc.arg(razorpay_customer_id)::text
WHERE id = sqlc.arg(id)
  AND razorpay_customer_id IS NULL;

-- name: SetRazorpaySubscriptionID :exec
-- Bind an account to its Razorpay subscription, ONCE. Same write-once rule as
-- the customer binding: the subscription is the thing reach() re-reads, so a
-- later delivery must not be able to point the account at another subscription.
UPDATE users
SET razorpay_subscription_id = sqlc.arg(razorpay_subscription_id)::text
WHERE id = sqlc.arg(id)
  AND razorpay_subscription_id IS NULL;

-- name: GetRazorpayCustomerID :one
-- Which Razorpay customer to ask the provider about for this account. NULL
-- means the account has never transacted.
SELECT razorpay_customer_id
FROM users
WHERE id = $1;

-- name: GetRazorpaySubscriptionID :one
-- Which Razorpay subscription to re-read for this account. NULL means no
-- subscription was ever bound.
SELECT razorpay_subscription_id
FROM users
WHERE id = $1;

-- name: GetUserIDByRazorpayCustomer :one
-- Resolve a Razorpay customer back to one of our accounts. This is the
-- direction a webhook needs: a delivery names the customer, never the user.
-- No rows means the customer is not ours.
SELECT id
FROM users
WHERE razorpay_customer_id = sqlc.arg(razorpay_customer_id)::text;

-- name: SetRazorpayEntitlement :exec
-- How far the Razorpay subscription reaches, from Razorpay's current view of
-- the subscription. It writes the SOURCE column, not the plan: users.pro_until
-- is derived by the schema as the furthest of its sources (migration 0322)
-- and refuses assignment, so clearing this column says "Razorpay confers
-- nothing", never "this account is not Pro".
UPDATE users
SET pro_until_razorpay = sqlc.narg(pro_until)
WHERE id = sqlc.arg(id);

-- name: ListSubscribersNearProExpiryRazorpay :many
-- The reconciler's second pass for Razorpay: accounts bound to a Razorpay
-- subscription whose plan expiry falls inside a window around now, so a
-- renewal whose webhook was never delivered is repaired on the next run.
-- The window is a predicate on pro_until_razorpay, NEVER on the derived
-- pro_until (same reason as ListSubscribersNearProExpiryStripe).
SELECT id, razorpay_customer_id, pro_until_razorpay
FROM users
WHERE razorpay_customer_id IS NOT NULL
  AND pro_until_razorpay >= sqlc.arg(from_time)
  AND pro_until_razorpay < sqlc.arg(to_time)
LIMIT sqlc.arg(max_rows);
