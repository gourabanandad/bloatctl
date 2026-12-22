# Documentation site

This is a dependency-free static site. It works from the `docs/` directory on
both GitHub Pages and Vercel. No build command is needed.

## GitHub Pages

1. Open **Settings → Pages**.
2. Under **Build and deployment**, choose **GitHub Actions** as the source.
3. Generate a dedicated APT signing key and add `APT_SIGNING_PRIVATE_KEY` and
   `APT_SIGNING_PASSPHRASE` as repository Actions secrets. See the root README.
4. Push a version tag to deploy the docs and signed APT repository together.

The release workflow copies `docs/` to the site root and publishes the package
repository under `/apt`. Relative CSS paths work at the project-site URL.
APT clients add `https://gourabanandad.github.io/bloatctl/apt` as the signed
`stable` repository, then install with `sudo apt install bloatctl`.

## Vercel

1. Import the GitHub repository into Vercel.
2. Set **Root Directory** to `docs`.
3. Choose the **Other** framework preset.
4. Leave the build command empty and set the output directory to `.`.
5. Deploy.

Vercel hosts the docs site only. Keep GitHub Pages enabled with the Actions
source to host the signed APT repository.

The site uses only HTML and CSS. It needs no package installation or build step.
