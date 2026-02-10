# Container Registry Setup

## GitHub Container Registry Authentication

To push images to ghcr.io, you need a Personal Access Token (PAT) with `write:packages` scope.

### Option 1: Create New Token (Recommended)

1. Go to GitHub → Settings → Developer settings → Personal access tokens → Tokens (classic)
2. Click "Generate new token (classic)"
3. Give it a name: "Docker GHCR Push"
4. Select scopes:
   - ✅ `write:packages` (Upload packages to GitHub Package Registry)
   - ✅ `read:packages` (Download packages from GitHub Package Registry)
   - ✅ `delete:packages` (Delete packages from GitHub Package Registry)
5. Click "Generate token"
6. Copy the token (you won't see it again!)

### Option 2: Use gh CLI with write:packages scope

```bash
# Create token with packages scope
gh auth refresh -h github.com -s write:packages

# Login to Docker
gh auth token | docker login ghcr.io -u mwhite42 --password-stdin
```

### Login to Registry

```bash
# Using your PAT
export GITHUB_TOKEN="ghp_your_token_here"
echo $GITHUB_TOKEN | docker login ghcr.io -u mwhite42 --password-stdin

# Or save to file
echo $GITHUB_TOKEN > ~/.github-token
chmod 600 ~/.github-token
cat ~/.github-token | docker login ghcr.io -u mwhite42 --password-stdin
```

## Pushing Images

### To Personal Registry

```bash
# Tag image
docker tag ghcr.io/geal-ai/hpe-specs-assistant:latest \
  ghcr.io/mwhite42/hpe-specs-assistant:latest

# Push
docker push ghcr.io/mwhite42/hpe-specs-assistant:latest
```

### To Organization Registry (geal-ai)

You need admin access to the `geal-ai` organization.

```bash
# Login with org access
echo $GITHUB_TOKEN | docker login ghcr.io -u geal-ai --password-stdin

# Push
docker push ghcr.io/geal-ai/hpe-specs-assistant:latest
```

## Making Images Public

By default, images are private. To make public:

1. Go to https://github.com/users/mwhite42/packages/container/hpe-specs-assistant
2. Click "Package settings"
3. Scroll to "Danger Zone"
4. Click "Change visibility"
5. Select "Public"

## Pull Without Authentication (Public Images)

```bash
docker pull ghcr.io/mwhite42/hpe-specs-assistant:latest
```

## Using in Docker Compose

### Public Image

```yaml
services:
  hpe-specs:
    image: ghcr.io/mwhite42/hpe-specs-assistant:latest
    # ... rest of config
```

### Private Image

```bash
# Login first
echo $GITHUB_TOKEN | docker login ghcr.io -u mwhite42 --password-stdin

# Then pull/run
docker-compose up -d
```

## Verifying Push

```bash
# Check image exists
curl -H "Authorization: Bearer $GITHUB_TOKEN" \
  https://ghcr.io/v2/mwhite42/hpe-specs-assistant/tags/list

# Pull and test
docker pull ghcr.io/mwhite42/hpe-specs-assistant:latest
docker run --rm ghcr.io/mwhite42/hpe-specs-assistant:latest --help
```

## Troubleshooting

### Permission Denied

```
error from registry: permission_denied: The token provided does not match expected scopes.
```

**Solution:** Token needs `write:packages` scope. Create new token with proper permissions.

### Unauthorized

```
unauthorized: authentication required
```

**Solution:** Login again with proper credentials:
```bash
gh auth refresh -h github.com -s write:packages
gh auth token | docker login ghcr.io -u mwhite42 --password-stdin
```

### Can't Find Package

**Solution:** Package might be private. Login first or make package public.

## Alternative: Docker Hub

If GitHub Container Registry causes issues, use Docker Hub:

```bash
# Login
docker login

# Tag
docker tag ghcr.io/geal-ai/hpe-specs-assistant:latest \
  mwhite42/hpe-specs-assistant:latest

# Push
docker push mwhite42/hpe-specs-assistant:latest
```

## For CI/CD

Store token in GitHub Secrets:
- Go to repo → Settings → Secrets and variables → Actions
- Add secret: `GHCR_TOKEN` with your PAT value

In GitHub Actions:
```yaml
- name: Login to GHCR
  uses: docker/login-action@v2
  with:
    registry: ghcr.io
    username: ${{ github.actor }}
    password: ${{ secrets.GHCR_TOKEN }}

- name: Push image
  run: docker push ghcr.io/mwhite42/hpe-specs-assistant:latest
```
