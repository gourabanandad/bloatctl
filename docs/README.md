# Documentation site

This is a dependency-free static site. It works from the `docs/` directory on
both GitHub Pages and Vercel. No build command is needed.

## GitHub Pages

1. Push the repository to GitHub.
2. Open **Settings → Pages**.
3. Under **Build and deployment**, choose **Deploy from a branch**.
4. Choose the `main` branch and `/docs` folder, then save.

GitHub Pages will publish `docs/index.html` and load `docs/styles.css` using a
relative URL, including when the site uses a project subpath.

## Vercel

1. Import the GitHub repository into Vercel.
2. Set **Root Directory** to `docs`.
3. Choose the **Other** framework preset.
4. Leave the build command empty and set the output directory to `.`.
5. Deploy.

The site uses only HTML and CSS. It needs no package installation or build
step.
