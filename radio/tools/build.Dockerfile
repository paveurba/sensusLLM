# The build and test system of the radio app: the one sensus-kit's own CI uses (kit/.github/actions/setup), so the program is made the same way.
#   docker build -t sensusllm-radio-build -f radio/tools/build.Dockerfile radio/tools
#   docker run --rm -v "$PWD":/src -w /src/radio sensusllm-radio-build make          (or: xvfb-run -a -s '-screen 0 1024x1200x24' make test)
FROM registry.fedoraproject.org/fedora:45
RUN dnf -y -q install --setopt=install_weak_deps=False git make gcc clang lld llvm python3 uv ImageMagick zip unzip diffutils findutils \
      fontconfig google-noto-sans-fonts xorg-x11-server-Xvfb libglvnd-gles libglvnd-egl mesa-dri-drivers mesa-libEGL mesa-libGL libxkbcommon dbus-libs glib2 freetype \
 && dnf clean all && git config --global --add safe.directory '*'
ENV UV_PYTHON_INSTALL_DIR=/opt/uv-python UV_CACHE_DIR=/opt/uv-cache LIBGL_ALWAYS_SOFTWARE=1
# Fedora's uv loads no Python by itself; the tests' packages are fetched once here so that a run needs no network for them
RUN uv python install 3.13 && uv run --no-project --python 3.13 --with PySide6-Essentials --with unicorn --with pillow python -c "import PySide6, unicorn" && chmod -R a+rwX /opt/uv-cache /opt/uv-python
